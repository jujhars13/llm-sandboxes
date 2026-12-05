package sandbox

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"

	"github.com/jujhars13/llm-sandboxes/internal/config"
	"github.com/jujhars13/llm-sandboxes/internal/incusx"
	"github.com/jujhars13/llm-sandboxes/internal/incusx/fake"
)

const globalYAML = `
network: {bridge: sandybr0, cidr: 10.88.0.0/24, proxy: 10.88.0.1:3128, build_ip: 10.88.0.2}
images:
  sandy-base:    {base: images:ubuntu/26.04/cloud, cloud_init: images/base.yaml}
  sandy-default: {from: sandy-base, cloud_init: images/default.yaml}
default_image: sandy-default
allowlist: [api.anthropic.com]
sizes:
  default: {cpu: 4, memory: 8GiB, disk: 30GiB}
harnesses:
  claude:
    cmd: [claude]
    secrets: [ANTHROPIC_API_KEY]
    env: {DISABLE_AUTOUPDATER: "1"}
  shell:
    cmd: [bash, -l]
secrets:
  ANTHROPIC_API_KEY: {file: ~/.config/sandy/secrets/anthropic}
  GITHUB_TOKEN:      {keyring: sandy/github}
`

type fakeSecrets struct{ asked []string }

func (f *fakeSecrets) Resolve(_ context.Context, names []string) (map[string]string, error) {
	f.asked = append(f.asked, names...)
	out := map[string]string{}
	for _, n := range names {
		out[n] = "value-of-" + n
	}
	return out, nil
}

type harness struct {
	m       *Manager
	srv     *fake.Server
	secrets *fakeSecrets
	home    string
	code    string // a mount source
	log     *bytes.Buffer
}

// setup writes a config dir with one sandbox, proj1, mounting code at /work
// (rw) and data at /data (ro).
func setup(t *testing.T) *harness {
	t.Helper()
	home := t.TempDir()
	dir := filepath.Join(home, ".config", "sandy")
	code := filepath.Join(home, "code", "proj1")
	data := filepath.Join(home, "data")
	for _, d := range []string{filepath.Join(dir, "sandboxes"), filepath.Join(dir, "images"), code, data} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{
		"config.yaml":         globalYAML,
		"images/base.yaml":    "#cloud-config\n",
		"images/default.yaml": "#cloud-config\n",
		"sandboxes/proj1.yaml": `
name: proj1
size: default
ip: 10.88.0.21
harness: claude
mounts:
  - {source: ~/code/proj1, path: /work, mode: rw}
  - {source: ~/data, path: /data, mode: ro}
env: {GOFLAGS: -mod=mod}
secrets: [GITHUB_TOKEN]
`,
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cfg, _, err := config.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	srv := fake.New()
	sec := &fakeSecrets{}
	var log bytes.Buffer
	return &harness{
		m: &Manager{
			Incus:    incusx.New(srv),
			Config:   cfg,
			Home:     home,
			Secrets:  sec,
			StateDir: filepath.Join(home, ".local", "state", "sandy"),
			Log:      &log,
			Now:      func() time.Time { return time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC) },
		},
		srv: srv, secrets: sec, home: home, code: code, log: &log,
	}
}

func TestDeviceName(t *testing.T) {
	for in, want := range map[string]string{
		"/work":          "work",
		"/data":          "m-data",
		"/home/agent/.x": "m-home-agent-x",
		"/Cache/Pip":     "m-cache-pip",
	} {
		if got := DeviceName(in); got != want {
			t.Errorf("DeviceName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSpec(t *testing.T) {
	e := setup(t)
	s, _ := e.m.Config.Sandbox("proj1")
	spec, err := e.m.Spec(s, "fastpool")
	if err != nil {
		t.Fatal(err)
	}
	if spec.Name != "proj1" || spec.Image != "sandy-default" || !slices.Equal(spec.Profiles, []string{"default"}) {
		t.Errorf("spec = %+v", spec)
	}
	wantCfg := map[string]string{
		"limits.cpu": "4", "limits.memory": "8GiB",
		incusx.KeyIP: "10.88.0.21", incusx.KeyFile: s.File, incusx.KeyProxy: "10.88.0.1:3128",
	}
	if !maps.Equal(spec.Config, wantCfg) {
		t.Errorf("config = %v, want %v", spec.Config, wantCfg)
	}
	d := spec.Devices
	if !maps.Equal(d["eth0"], map[string]string{"type": "nic", "network": "sandybr0", "name": "eth0", "ipv4.address": "10.88.0.21"}) {
		t.Errorf("eth0 = %v", d["eth0"])
	}
	if !maps.Equal(d["root"], map[string]string{"type": "disk", "path": "/", "pool": "fastpool", "size": "30GiB"}) {
		t.Errorf("root = %v", d["root"])
	}
	if d["work"]["source"] != e.code || d["work"]["path"] != "/work" || d["work"]["io.bus"] != "virtiofs" || d["work"]["readonly"] != "" {
		t.Errorf("work = %v", d["work"])
	}
	if d["m-data"]["readonly"] != "true" || d["m-data"]["io.bus"] != "virtiofs" {
		t.Errorf("m-data = %v", d["m-data"])
	}
}

func TestSpecRefusesCloneForNow(t *testing.T) {
	e := setup(t)
	s, _ := e.m.Config.Sandbox("proj1")
	s.Mounts[0].Mode = config.ModeClone
	if _, err := e.m.Spec(s, "default"); err == nil || !strings.Contains(err.Error(), "clone") {
		t.Fatalf("err = %v, want a clone-not-implemented error", err)
	}
}

func TestUpCreatesStartsAndStamps(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	if err := e.m.Up(ctx, "proj1"); err != nil {
		t.Fatal(err)
	}
	inst, ok := e.srv.Instance("proj1")
	if !ok || inst.StatusCode != api.Running {
		t.Fatalf("instance = %+v", inst)
	}
	if inst.Config[incusx.KeyStarted] != "2026-12-05T10:00:00Z" || inst.Config[incusx.KeyManaged] != "true" {
		t.Errorf("config = %v", inst.Config)
	}

	// Second up is a no-op.
	e.srv.Calls = nil
	if err := e.m.Up(ctx, "proj1"); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(e.srv.Calls, "CreateInstance") || slices.Contains(e.srv.Calls, "UpdateInstanceState:start") {
		t.Errorf("second up should not create or start: %v", e.srv.Calls)
	}
}

type fakeProxy struct {
	err   error
	calls int
}

func (p *fakeProxy) Up(context.Context) error { p.calls++; return p.err }

func TestUpStartsProxyFirst(t *testing.T) {
	e := setup(t)
	p := &fakeProxy{}
	e.m.Proxy = p
	if err := e.m.Up(context.Background(), "proj1"); err != nil {
		t.Fatal(err)
	}
	if p.calls != 1 {
		t.Errorf("proxy.Up calls = %d", p.calls)
	}

	e = setup(t)
	e.m.Proxy = &fakeProxy{err: errors.New("docker not found")}
	err := e.m.Up(context.Background(), "proj1")
	if err == nil || !strings.Contains(err.Error(), "proxy: docker not found") {
		t.Fatalf("err = %v", err)
	}
	if _, ok := e.srv.Instance("proj1"); ok {
		t.Error("nothing should be created when the proxy fails")
	}
}

func TestUpRefusesUnmanagedInstance(t *testing.T) {
	e := setup(t)
	if _, err := e.srv.CreateInstance(api.InstancesPost{Name: "proj1", Type: api.InstanceTypeVM}); err != nil {
		t.Fatal(err)
	}
	if err := e.m.Up(context.Background(), "proj1"); !errors.Is(err, ErrNotManaged) {
		t.Fatalf("err = %v, want ErrNotManaged", err)
	}
}

func TestUpRunsFilesystemChecks(t *testing.T) {
	e := setup(t)
	if err := os.RemoveAll(e.code); err != nil {
		t.Fatal(err)
	}
	err := e.m.Up(context.Background(), "proj1")
	if err == nil || !strings.Contains(err.Error(), "mounts[0]") {
		t.Fatalf("err = %v, want a missing-mount error", err)
	}
	if _, ok := e.srv.Instance("proj1"); ok {
		t.Error("nothing should be created when checks fail")
	}
}

func TestExecBuildsEnvAndRunsAsAgent(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	if err := e.m.Up(ctx, "proj1"); err != nil {
		t.Fatal(err)
	}
	var got api.InstanceExecPost
	e.srv.Exec = func(_ string, req api.InstanceExecPost, _ *incus.InstanceExecArgs) int {
		got = req
		return 42
	}
	code, err := e.m.Exec(ctx, "proj1", ExecOptions{Args: []string{"--resume"}, Term: "xterm-kitty"})
	if err != nil {
		t.Fatal(err)
	}
	if code != 42 {
		t.Errorf("code = %d", code)
	}
	if !slices.Equal(got.Command, []string{"claude", "--resume"}) {
		t.Errorf("command = %v", got.Command)
	}
	if got.User != AgentUID || got.Group != AgentGID || got.Cwd != "/work" {
		t.Errorf("user/group/cwd = %d/%d/%s", got.User, got.Group, got.Cwd)
	}
	want := map[string]string{ //nolint:gosec // fake secret values
		"HOME": "/home/agent", "TERM": "xterm-kitty",
		"HTTPS_PROXY":         "http://10.88.0.1:3128",
		"DISABLE_AUTOUPDATER": "1", "GOFLAGS": "-mod=mod",
		"ANTHROPIC_API_KEY": "value-of-ANTHROPIC_API_KEY",
		"GITHUB_TOKEN":      "value-of-GITHUB_TOKEN",
	}
	for k, v := range want {
		if got.Environment[k] != v {
			t.Errorf("env %s = %q, want %q", k, got.Environment[k], v)
		}
	}
	for _, arg := range got.Command {
		if strings.Contains(arg, "value-of-") {
			t.Error("secret value in argv")
		}
	}
}

func TestShellWithoutSecretsAndOtherHarness(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	if err := e.m.Up(ctx, "proj1"); err != nil {
		t.Fatal(err)
	}
	var got api.InstanceExecPost
	e.srv.Exec = func(_ string, req api.InstanceExecPost, _ *incus.InstanceExecArgs) int { got = req; return 0 }

	if _, err := e.m.Exec(ctx, "proj1", ExecOptions{Command: []string{"bash", "-l"}, NoSecrets: true}); err != nil {
		t.Fatal(err)
	}
	if len(e.secrets.asked) != 0 {
		t.Errorf("--no-secrets still resolved %v", e.secrets.asked)
	}
	if _, ok := got.Environment["ANTHROPIC_API_KEY"]; ok || !slices.Equal(got.Command, []string{"bash", "-l"}) {
		t.Errorf("req = %+v", got)
	}

	// A harness with no secrets of its own still gets the sandbox's.
	if _, err := e.m.Exec(ctx, "proj1", ExecOptions{Harness: "shell"}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(e.secrets.asked, []string{"GITHUB_TOKEN"}) {
		t.Errorf("asked = %v", e.secrets.asked)
	}
	if _, err := e.m.Exec(ctx, "proj1", ExecOptions{Harness: "nope"}); err == nil {
		t.Error("unknown harness should fail")
	}
}

func TestExecNeedsRunningSandbox(t *testing.T) {
	e := setup(t)
	_, err := e.m.Exec(context.Background(), "proj1", ExecOptions{})
	if err == nil || !strings.Contains(err.Error(), "sandy up proj1") {
		t.Fatalf("err = %v", err)
	}
}

func TestDownCollectsAuditThenDeletes(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	if err := e.m.Up(ctx, "proj1"); err != nil {
		t.Fatal(err)
	}
	e.srv.Exec = func(_ string, req api.InstanceExecPost, args *incus.InstanceExecArgs) int {
		if req.Command[0] != "ausearch" || req.User != 0 || req.Environment["HOME"] != "/root" {
			t.Errorf("audit exec = %+v", req)
		}
		_, _ = fmt.Fprint(args.Stdout, "type=EXECVE msg=audit(...)")
		return 0
	}
	dir, err := e.m.Down(ctx, "proj1", false)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(e.m.StateDir, "logs", "proj1", "20261205T100000Z"); dir != want {
		t.Errorf("dir = %s, want %s", dir, want)
	}
	b, err := os.ReadFile(filepath.Join(dir, "audit.txt")) //nolint:gosec // test temp dir
	if err != nil || !strings.Contains(string(b), "EXECVE") {
		t.Errorf("audit.txt = %q, %v", b, err)
	}
	if _, ok := e.srv.Instance("proj1"); ok {
		t.Error("instance not deleted")
	}
}

func TestDownRefusesWhenCollectionFails(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	if err := e.m.Up(ctx, "proj1"); err != nil {
		t.Fatal(err)
	}
	e.srv.Exec = func(string, api.InstanceExecPost, *incus.InstanceExecArgs) int { return 127 } // no ausearch
	if _, err := e.m.Down(ctx, "proj1", false); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("err = %v, want a refusal mentioning --force", err)
	}
	if _, ok := e.srv.Instance("proj1"); !ok {
		t.Fatal("instance deleted despite failed collection")
	}
	if _, err := e.m.Down(ctx, "proj1", true); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.srv.Instance("proj1"); ok {
		t.Error("--force should delete")
	}
}

func TestDownRefusesUnmanaged(t *testing.T) {
	e := setup(t)
	if _, err := e.srv.CreateInstance(api.InstancesPost{Name: "m0a", Type: api.InstanceTypeVM}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.m.Down(context.Background(), "m0a", true); !errors.Is(err, ErrNotManaged) {
		t.Fatalf("err = %v, want ErrNotManaged even with --force", err)
	}
	if _, ok := e.srv.Instance("m0a"); !ok {
		t.Fatal("unmanaged instance deleted")
	}
}

func TestList(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	if err := e.m.Up(ctx, "proj1"); err != nil {
		t.Fatal(err)
	}
	e.srv.SetIPv4("proj1", "10.88.0.21")
	// A managed instance whose file is gone, and a hand-made VM.
	if err := e.m.Incus.Create(ctx, incusx.Spec{Name: "orphan", Image: "x", Config: map[string]string{incusx.KeyIP: "10.88.0.40"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.srv.CreateInstance(api.InstancesPost{Name: "m0a", Type: api.InstanceTypeVM}); err != nil {
		t.Fatal(err)
	}
	rows, err := e.m.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %+v, want proj1 and orphan only", rows)
	}
	if r := rows[1]; r.Name != "proj1" || r.Status != "Running" || r.IP != "10.88.0.21" || !r.Defined || r.Image != "sandy-default" {
		t.Errorf("proj1 row = %+v", r)
	}
	if r := rows[0]; r.Name != "orphan" || r.Defined || r.IP != "10.88.0.40" {
		t.Errorf("orphan row = %+v", r)
	}
}

// TestWithoutConfig: ls, shell and down work from Incus alone, for a
// sandbox whose config is gone; run needs the sandbox file.
func TestWithoutConfig(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	if err := e.m.Up(ctx, "proj1"); err != nil {
		t.Fatal(err)
	}
	e.m.Config, e.m.Secrets = nil, nil

	rows, err := e.m.List(ctx)
	if err != nil || len(rows) != 1 || rows[0].Name != "proj1" || rows[0].Defined || rows[0].Status != "Running" {
		t.Fatalf("ls: %+v, %v", rows, err)
	}

	var got api.InstanceExecPost
	e.srv.Exec = func(_ string, req api.InstanceExecPost, _ *incus.InstanceExecArgs) int { got = req; return 0 }
	if _, err := e.m.Exec(ctx, "proj1", ExecOptions{Command: []string{"bash", "-l"}}); err != nil {
		t.Fatal(err)
	}
	if got.User != AgentUID || got.Cwd != WorkPath || got.Environment["HTTPS_PROXY"] != "http://10.88.0.1:3128" {
		t.Errorf("shell exec = user %d cwd %q env %v", got.User, got.Cwd, got.Environment)
	}
	for k := range got.Environment {
		if k == "GOFLAGS" || k == "GITHUB_TOKEN" || k == "ANTHROPIC_API_KEY" {
			t.Errorf("%s set without a sandbox file", k)
		}
	}

	if _, err := e.m.Exec(ctx, "proj1", ExecOptions{}); err == nil || !strings.Contains(err.Error(), "no sandbox file") {
		t.Errorf("run without config: %v", err)
	}
	if _, err := e.m.Exec(ctx, "nope", ExecOptions{Command: []string{"bash"}}); err == nil || !strings.Contains(err.Error(), "doesn't exist") {
		t.Errorf("shell on a missing sandbox: %v", err)
	}

	e.srv.Exec = nil
	if _, err := e.m.Down(ctx, "proj1", false); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.srv.Instance("proj1"); ok {
		t.Error("down without config left the instance")
	}
}

// An instance from before KeyProxy existed: the shell gets no proxy
// variables (the image's login profile sets them) rather than broken ones.
func TestShellWithoutConfigOrProxyKey(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	if err := e.m.Incus.Create(ctx, incusx.Spec{Name: "old", Image: "x"}); err != nil {
		t.Fatal(err)
	}
	if err := e.m.Incus.Start(ctx, "old"); err != nil {
		t.Fatal(err)
	}
	e.m.Config = nil
	var got api.InstanceExecPost
	e.srv.Exec = func(_ string, req api.InstanceExecPost, _ *incus.InstanceExecArgs) int { got = req; return 0 }
	if _, err := e.m.Exec(ctx, "old", ExecOptions{Command: []string{"bash", "-l"}}); err != nil {
		t.Fatal(err)
	}
	if _, ok := got.Environment["HTTPS_PROXY"]; ok || got.Cwd != "/home/agent" {
		t.Errorf("env %v cwd %q", got.Environment, got.Cwd)
	}
}

func TestIPAndAuditLog(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	if err := e.m.Up(ctx, "proj1"); err != nil {
		t.Fatal(err)
	}
	e.m.Config = nil // both work without the config
	if ip, _, err := e.m.ProxySource(ctx, "proj1"); err != nil || ip != "10.88.0.21" {
		t.Errorf("ProxySource = %q, %v", ip, err)
	}
	if _, _, err := e.m.ProxySource(ctx, "nope"); !errors.Is(err, incusx.ErrNotFound) {
		t.Errorf("IP of missing sandbox: %v", err)
	}

	var cmds []string
	e.srv.Exec = func(_ string, req api.InstanceExecPost, args *incus.InstanceExecArgs) int {
		cmds = append(cmds, strings.Join(req.Command, " "))
		if req.User != 0 {
			t.Errorf("audit read as uid %d, want root", req.User)
		}
		_, _ = io.WriteString(args.Stdout, "type=EXECVE ...\n")
		return 1 // ausearch: no matches is fine
	}
	var out bytes.Buffer
	if err := e.m.AuditLog(ctx, "proj1", &out, false); err != nil || out.String() != "type=EXECVE ...\n" {
		t.Errorf("audit: %q, %v", out.String(), err)
	}
	if err := e.m.AuditLog(ctx, "proj1", &out, true); err == nil {
		t.Error("tail exiting 1 should be an error")
	}
	if len(cmds) != 2 || cmds[0] != "ausearch --interpret --input-logs" || !strings.HasPrefix(cmds[1], "tail -n 50 -F") {
		t.Errorf("cmds = %q", cmds)
	}
}

// An empty audit result means collection is broken (it once was: ausearch
// read stdin over exec), so down must refuse rather than save an empty log.
func TestDownRefusesEmptyAudit(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	if err := e.m.Up(ctx, "proj1"); err != nil {
		t.Fatal(err)
	}
	e.srv.Exec = func(string, api.InstanceExecPost, *incus.InstanceExecArgs) int { return 1 }
	if _, err := e.m.Down(ctx, "proj1", false); err == nil || !strings.Contains(err.Error(), "no events") {
		t.Fatalf("err = %v", err)
	}
	if _, ok := e.srv.Instance("proj1"); !ok {
		t.Fatal("deleted despite an empty audit log")
	}
	if _, err := e.m.Down(ctx, "proj1", true); err != nil {
		t.Fatalf("--force: %v", err)
	}
}
