package proxy

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jujhars13/llm-sandboxes/assets"
	"github.com/jujhars13/llm-sandboxes/internal/config"
)

// fakeDocker records docker calls and answers `container inspect` with status.
type fakeDocker struct {
	status string
	calls  []string
}

func (f *fakeDocker) run(_ context.Context, name string, args ...string) ([]byte, error) {
	call := name + " " + strings.Join(args, " ")
	f.calls = append(f.calls, call)
	switch {
	case strings.Contains(call, "container inspect"):
		if f.status == NotCreated {
			return nil, errors.New("docker container inspect: exit status 1: Error: No such container: sandy-proxy")
		}
		return []byte(f.status + "\n"), nil
	case strings.Contains(call, " up --detach"):
		f.status = "running"
	}
	return nil, nil
}

// verbs returns the calls without inspects, shortened to their verb.
func (f *fakeDocker) verbs() []string {
	var out []string
	for _, c := range f.calls {
		switch {
		case strings.Contains(c, "container inspect"):
		case strings.Contains(c, "compose") && strings.Contains(c, " up "):
			out = append(out, "up")
		case strings.Contains(c, "container restart"):
			out = append(out, "restart")
		default:
			out = append(out, c)
		}
	}
	f.calls = nil
	return out
}

func newProxy(t *testing.T, d *fakeDocker) *Proxy {
	t.Helper()
	g, err := config.ParseGlobal([]byte(`
network: {bridge: sandybr0, cidr: 10.88.0.0/24, proxy: 10.88.0.1:3128}
images: {base: {base: images:ubuntu/26.04/cloud, cloud_init: images/base.yaml}}
default_image: base
allowlist: [api.anthropic.com]
harnesses: {shell: {cmd: [bash]}}
`))
	if err != nil {
		t.Fatal(err)
	}
	return &Proxy{
		Dir:    filepath.Join(t.TempDir(), "state", "proxy"),
		Global: g,
		Run:    d.run,
		Dial: func(context.Context, string, string) (net.Conn, error) {
			a, b := net.Pipe()
			_ = b.Close()
			return a, nil
		},
	}
}

func equal(a, b []string) bool { return strings.Join(a, ",") == strings.Join(b, ",") }

func TestUpLifecycle(t *testing.T) {
	ctx := context.Background()
	d := &fakeDocker{status: NotCreated}
	p := newProxy(t, d)

	// First up: files rendered, container created, no restart.
	if err := p.Up(ctx); err != nil {
		t.Fatal(err)
	}
	if got := d.verbs(); !equal(got, []string{"up"}) {
		t.Errorf("first up: %v", got)
	}
	for _, name := range []string{assets.ComposeFile, assets.SmokescreenFile, assets.ACLFile} {
		fi, err := os.Stat(filepath.Join(p.Dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != 0o644 {
			t.Errorf("%s mode %v", name, fi.Mode())
		}
	}
	if fi, _ := os.Stat(p.Dir); fi.Mode().Perm() != 0o700 {
		t.Errorf("dir mode %v", fi.Mode())
	}

	// Running and unchanged: nothing to do.
	if err := p.Up(ctx); err != nil {
		t.Fatal(err)
	}
	if got := d.verbs(); len(got) != 0 {
		t.Errorf("no-op up: %v", got)
	}

	// Allowlist changed: compose up is a no-op for bind-mounted content,
	// so the container is restarted.
	p.Global.Allowlist = append(p.Global.Allowlist, "pypi.org")
	if err := p.Up(ctx); err != nil {
		t.Fatal(err)
	}
	if got := d.verbs(); !equal(got, []string{"up", "restart"}) {
		t.Errorf("acl change: %v", got)
	}
	acl, _ := os.ReadFile(filepath.Join(p.Dir, assets.ACLFile))
	if !strings.Contains(string(acl), `"pypi.org"`) {
		t.Errorf("acl not re-rendered:\n%s", acl)
	}

	// Stopped: compose up starts it again, no extra restart.
	d.status = "exited"
	if err := p.Up(ctx); err != nil {
		t.Fatal(err)
	}
	if got := d.verbs(); !equal(got, []string{"up"}) {
		t.Errorf("stopped: %v", got)
	}

	// Restart always restarts.
	if err := p.Restart(ctx); err != nil {
		t.Fatal(err)
	}
	if got := d.verbs(); !equal(got, []string{"up", "restart"}) {
		t.Errorf("restart: %v", got)
	}
}

func TestComposeArgs(t *testing.T) {
	d := &fakeDocker{status: NotCreated}
	p := newProxy(t, d)
	if err := p.Up(context.Background()); err != nil {
		t.Fatal(err)
	}
	want := "docker compose --project-name sandy --file " + filepath.Join(p.Dir, "compose.yaml") + " up --detach --quiet-pull"
	found := false
	for _, c := range d.calls {
		found = found || c == want
	}
	if !found {
		t.Errorf("calls %q, want %q", d.calls, want)
	}
}

func TestStatusNotCreated(t *testing.T) {
	p := newProxy(t, &fakeDocker{status: NotCreated})
	if s, err := p.Status(context.Background()); err != nil || s != NotCreated {
		t.Errorf("status = %q, %v", s, err)
	}
}

func TestUpNotListening(t *testing.T) {
	p := newProxy(t, &fakeDocker{status: NotCreated})
	p.ReadyTimeout = 300 * time.Millisecond
	p.Dial = func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("connect: connection refused")
	}
	err := p.Up(context.Background())
	if !errors.Is(err, ErrNotListening) || !strings.Contains(err.Error(), "sandybr0") {
		t.Errorf("err = %v", err)
	}
}

func TestUpBadConfigWritesNothing(t *testing.T) {
	d := &fakeDocker{status: NotCreated}
	p := newProxy(t, d)
	p.Global.Allowlist = []string{"Not A Host"}
	if err := p.Up(context.Background()); err == nil {
		t.Fatal("want a validation error")
	}
	if _, err := os.Stat(p.Dir); !os.IsNotExist(err) {
		t.Errorf("dir created on a bad config: %v", err)
	}
	if len(d.calls) != 0 {
		t.Errorf("docker called: %v", d.calls)
	}
}
