//go:build integration

package sandbox

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jujhars13/llm-sandboxes/internal/config"
	"github.com/jujhars13/llm-sandboxes/internal/incusx"
	"github.com/jujhars13/llm-sandboxes/internal/proxy"
)

// TestIntegrationUpExecDown runs a sandbox through up → run → shell → down
// on the real daemon, with an rw /work mount.
//
// The config is built in code so the sandbox can use an existing local image
// by its alias (SANDY_IT_IMAGE, default "m0-derived/test"), which isn't a
// valid image name in config.yaml.
func TestIntegrationUpExecDown(t *testing.T) {
	c, err := incusx.Connect()
	if err != nil {
		t.Skip(err)
	}
	image := os.Getenv("SANDY_IT_IMAGE")
	if image == "" {
		image = "m0-derived/test"
	}
	name := fmt.Sprintf("sandy-it-%d", time.Now().Unix()%100000)

	home := t.TempDir()
	dir := filepath.Join(home, "cfg")
	work := filepath.Join(home, "work")
	for _, d := range []string{filepath.Join(dir, "images"), work} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "images", "it.yaml"), []byte("#cloud-config\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "README"), []byte("from-host"), 0o644); err != nil {
		t.Fatal(err)
	}
	g, err := config.ParseGlobal([]byte(`
network: {bridge: sandybr0, cidr: 10.88.0.0/24, proxy: 10.88.0.1:3128}
images: {it: {base: images:ubuntu/26.04/cloud, cloud_init: images/it.yaml}}
default_image: it
allowlist: [api.anthropic.com]
sizes: {tiny: {cpu: 1, memory: 1GiB, disk: 10GiB}}
harnesses:
  probe: {cmd: [sh, -c, 'echo "uid=$(id -u) cwd=$PWD proxy=$HTTPS_PROXY foo=$FOO args=$*"; exit 3', probe]}
`))
	if err != nil {
		t.Fatal(err)
	}
	s, err := config.ParseSandbox([]byte(fmt.Sprintf(`
name: %s
size: tiny
ip: 10.88.0.249
harness: probe
mounts: [{source: %s, path: /work, mode: rw}]
env: {FOO: bar}
`, name, work)))
	if err != nil {
		t.Fatal(err)
	}
	s.Image = image // bypasses config validation on purpose, see above
	state := filepath.Join(home, "state")
	p := &proxy.Proxy{Dir: proxy.DefaultDir(state), Global: g, Log: testWriter{t}}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	if st, err := p.Status(ctx); err != nil {
		t.Skipf("docker: %v", err)
	} else if st != proxy.NotCreated {
		t.Skipf("sandy-proxy already exists (%s); this test would replace its config", st)
	}
	t.Cleanup(func() {
		// The compose file is under a temp dir that is about to go.
		out, err := exec.Command("docker", "compose", "--project-name", "sandy", "down").CombinedOutput()
		if err != nil {
			t.Errorf("removing sandy-proxy: %v\n%s", err, out)
		}
	})

	m := &Manager{
		Incus:    c,
		Proxy:    p,
		Config:   &config.Config{Dir: dir, Global: g, Sandboxes: map[string]*config.Sandbox{name: s}},
		Home:     home,
		StateDir: state,
		Log:      testWriter{t},
	}

	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if err := c.Delete(ctx, name); err != nil && !errors.Is(err, incusx.ErrNotFound) {
			t.Errorf("cleanup: %v (delete %s by hand)", err, name)
		}
	})

	if err := m.Up(ctx, name); err != nil {
		t.Fatal(err)
	}

	// run: the harness, as the agent, in /work, with proxy and sandbox env.
	var out bytes.Buffer
	code, err := m.Exec(ctx, name, ExecOptions{Args: []string{"a", "b"}, Stdout: &out})
	if err != nil {
		t.Fatal(err)
	}
	want := "uid=1000 cwd=/work proxy=http://10.88.0.1:3128 foo=bar args=a b"
	if code != 3 || strings.TrimSpace(out.String()) != want {
		t.Errorf("run: code=%d out=%q, want 3 and %q", code, out.String(), want)
	}

	// shell: a login shell reading a script from stdin; writes through the rw mount.
	out.Reset()
	code, err = m.Exec(ctx, name, ExecOptions{
		Command: []string{"bash", "-l"},
		Stdin:   strings.NewReader("cat /work/README; echo; echo from-guest > /work/out\n"),
		Stdout:  &out,
	})
	if err != nil || code != 0 || !strings.Contains(out.String(), "from-host") {
		t.Errorf("shell: code=%d err=%v out=%q", code, err, out.String())
	}
	b, err := os.ReadFile(filepath.Join(work, "out"))
	if err != nil || strings.TrimSpace(string(b)) != "from-guest" {
		t.Errorf("rw mount: %q, %v", b, err)
	}

	// egress: only the allowlist, and only through the proxy.
	for _, tt := range []struct{ url, want string }{
		{"https://api.anthropic.com/", "allowed"},
		{"https://example.com/", "denied"},
		{"http://169.254.169.254/", "denied"},
	} {
		out.Reset()
		// A denied CONNECT fails (000); a denied plain request gets the proxy's 407.
		script := `case $(curl -s -o /dev/null -w '%{http_code}' -m 15 "$1") in 000|407) echo denied;; *) echo allowed;; esac`
		if _, err := m.Exec(ctx, name, ExecOptions{Command: []string{"sh", "-c", script, "sh", tt.url}, Stdout: &out}); err != nil {
			t.Fatal(err)
		}
		if got := strings.TrimSpace(out.String()); got != tt.want {
			t.Errorf("%s: %s, want %s", tt.url, got, tt.want)
		}
	}
	out.Reset()
	if code, _ := m.Exec(ctx, name, ExecOptions{Command: []string{"curl", "-s", "--noproxy", "*", "-m", "5", "https://1.1.1.1"}, Stdout: &out}); code == 0 {
		t.Error("direct egress without the proxy worked")
	}

	rows, err := m.List(ctx)
	if err != nil || len(rows) == 0 || rows[0].Status != "Running" {
		t.Errorf("list: %+v, %v", rows, err)
	}

	// down: if the image has no auditd, collection fails and down must refuse.
	logs, err := m.Down(ctx, name, false)
	if err != nil {
		t.Logf("down refused as designed: %v", err)
		if _, gerr := c.Get(ctx, name); gerr != nil {
			t.Fatalf("down refused but the instance is gone: %v", gerr)
		}
		if logs, err = m.Down(ctx, name, true); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.Get(ctx, name); !errors.Is(err, incusx.ErrNotFound) {
		t.Errorf("instance still exists after down: %v", err)
	}
	t.Logf("logs in %s", logs)
}

type testWriter struct{ t *testing.T }

func (w testWriter) Write(p []byte) (int, error) {
	w.t.Log(strings.TrimRight(string(p), "\n"))
	return len(p), nil
}
