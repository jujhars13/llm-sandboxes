package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const examplesDir = "../../examples/config"

func TestExamplesLoad(t *testing.T) {
	c, warnings, err := Load(examplesDir)
	if err != nil {
		t.Fatalf("examples don't validate:\n%v", err)
	}
	if got := strings.Join(c.SandboxNames(), ","); got != "claude-review,proj1,scratch" {
		t.Errorf("sandboxes = %s", got)
	}
	proj1, err := c.Sandbox("proj1")
	if err != nil {
		t.Fatal(err)
	}
	if proj1.IP.String() != "10.88.0.21" || c.ImageFor(proj1) != "sandy-codex" {
		t.Errorf("proj1 ip=%s image=%s", proj1.IP, c.ImageFor(proj1))
	}
	sz, err := c.SizeFor(proj1)
	if err != nil || sz.CPU != 4 || sz.Memory.Raw != "8GiB" || sz.Disk.Bytes != 30<<30 {
		t.Errorf("proj1 size = %+v, %v", sz, err)
	}
	review, _ := c.Sandbox("claude-review")
	if c.ImageFor(review) != "sandy-default" {
		t.Errorf("claude-review should fall back to default_image, got %s", c.ImageFor(review))
	}
	if sz, _ := c.SizeFor(review); sz.CPU != 8 || sz.Memory.Raw != "16GiB" {
		t.Errorf("claude-review inline size = %+v", sz)
	}
	if c.Global.ImagesMaxAge.Hours() != 7*24 || c.Global.ImagesKeep != 3 {
		t.Errorf("images_max_age=%v keep=%d", c.Global.ImagesMaxAge, c.Global.ImagesKeep)
	}
	if c.Global.Network.Proxy.String() != "10.88.0.1:3128" {
		t.Errorf("proxy = %s", c.Global.Network.Proxy)
	}
	joined := strings.Join(warnings, "\n")
	for _, w := range []string{"claude-review.yaml: allowlist_extra", "proj1.yaml: snapshot_before_run", "scratch.yaml: ephemeral"} {
		if !strings.Contains(joined, w) {
			t.Errorf("missing warning %q in:\n%s", w, joined)
		}
	}
	// Every image's cloud-init file exists (sandbox mounts don't on a test host).
	if err := c.CheckFS(&Sandbox{Name: "x"}, t.TempDir()); err != nil {
		t.Errorf("cloud-init files: %v", err)
	}
}

func readExampleGlobal(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(examplesDir, GlobalFile))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestGlobalRejects(t *testing.T) {
	base := readExampleGlobal(t)
	tests := []struct {
		name, old, new, want string
	}{
		{"unknown key", "images_keep: 3", "images_keep: 3\nimage_keep: 4", "field image_keep not found"},
		{"bridge injection", "bridge: sandybr0", `bridge: 'x" accept #'`, "not a valid interface name"},
		{"bridge too long", "bridge: sandybr0", "bridge: sandybr0123456789", "not a valid interface name"},
		{"cidr host bits", "cidr: 10.88.0.0/24", "cidr: 10.88.0.5/24", "host bits"},
		{"proxy outside cidr", "proxy: 10.88.0.1:3128", "proxy: 10.99.0.1:3128", "not a host address"},
		{"proxy no port", "proxy: 10.88.0.1:3128", "proxy: 10.88.0.1", "line 7: \"10.88.0.1\" is not an ip:port"},
		{"build ip = proxy", "build_ip: 10.88.0.2", "build_ip: 10.88.0.1", "must differ"},
		{"broadcast build ip", "build_ip: 10.88.0.2", "build_ip: 10.88.0.255", "not a host address"},
		{"unknown from", "from: sandy-base,", "from: sandy-nope,", `unknown image "sandy-nope"`},
		{"base and from", "{from: sandy-base,", "{base: x, from: sandy-base,", "exactly one of base or from"},
		{"cycle", "sandy-base:    {base: images:ubuntu/26.04/cloud,", "sandy-base:    {from: sandy-codex,", "cycle"},
		{"bad default image", "default_image: sandy-default", "default_image: sandy-x", "default_image"},
		{"bad duration", "images_max_age: 7d", "images_max_age: 7 days", "invalid duration"},
		{"bad memory", "memory: 8GiB", "memory: 8G", "invalid size"},
		{"tiny disk", "disk: 20GiB", "disk: 1GiB", "disk must be at least"},
		{"bad allowlist", "- pypi.org", "- https://pypi.org", "not a lowercase hostname"},
		{"reserved harness env", `DISABLE_AUTOUPDATER: "1"`, `HTTPS_PROXY: ""`, "reserved"},
		{"secret in harness env", `DISABLE_AUTOUPDATER: "1"`, `OPENAI_API_KEY: x`, "list it under secrets"},
		{"undefined harness secret", "secrets: [OPENAI_API_KEY]\n  shell", "secrets: [NOPE_KEY]\n  shell", "NOPE_KEY is not defined"},
		{"secret with two sources", "{keyring: sandy/openai}", "{keyring: sandy/openai, file: /x}", "exactly one of keyring or file"},
		{"two documents", "images_keep: 3", "images_keep: 3\n---\nfoo: 1", "one YAML document"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if !strings.Contains(base, tt.old) {
				t.Fatalf("example config no longer contains %q", tt.old)
			}
			g, err := ParseGlobal([]byte(strings.Replace(base, tt.old, tt.new, 1)))
			if err == nil {
				err = g.Validate()
			}
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v\nwant containing %q", err, tt.want)
			}
		})
	}
}

func loadExampleGlobal(t *testing.T) *Global {
	t.Helper()
	g, err := ParseGlobal([]byte(readExampleGlobal(t)))
	if err != nil {
		t.Fatal(err)
	}
	return g
}

const goodSandbox = `
name: s1
size: small
ip: 10.88.0.30
harness: claude
mounts:
  - {source: ~/code/x, path: /work, mode: clone}
env: {GOFLAGS: -mod=mod}
secrets: [GITHUB_TOKEN]
`

func TestSandboxRejects(t *testing.T) {
	g := loadExampleGlobal(t)
	if s, err := ParseSandbox([]byte(goodSandbox)); err != nil {
		t.Fatal(err)
	} else if _, err := s.Validate(g); err != nil {
		t.Fatalf("good sandbox rejected: %v", err)
	}
	tests := []struct {
		name, old, new, want string
	}{
		{"unknown key", "harness: claude", "harness: claude\nharnes: x", "field harnes not found"},
		{"bad name", "name: s1", "name: S_1", "lowercase"},
		{"unknown size", "size: small", "size: huge", `unknown size "huge"`},
		{"inline unknown key", "size: small", "size: {cpu: 2, memory: 4GiB, disk: 20GiB, gpu: 1}", "field gpu not found"},
		{"inline too small", "size: small", "size: {cpu: 0, memory: 4GiB, disk: 20GiB}", "cpu must be"},
		{"ip outside", "ip: 10.88.0.30", "ip: 10.88.1.30", "not a host address"},
		{"ip network", "ip: 10.88.0.30", "ip: 10.88.0.0", "not a host address"},
		{"ip proxy", "ip: 10.88.0.30", "ip: 10.88.0.1", "proxy address"},
		{"ip build", "ip: 10.88.0.30", "ip: 10.88.0.2", "image builds"},
		{"no ip", "ip: 10.88.0.30\n", "", "ip is required"},
		{"bad ip", "ip: 10.88.0.30", "ip: banana", "line 4: \"banana\" is not an IP address"},
		{"unknown harness", "harness: claude", "harness: gemini", `unknown harness "gemini"`},
		{"unknown image", "harness: claude", "harness: claude\nimage: sandy-x", `unknown image "sandy-x"`},
		{"bad mode", "mode: clone", "mode: rwx", "must be clone, rw or ro"},
		{"relative path", "path: /work", "path: work", "clean absolute path"},
		{"system path", "path: /work", "path: /etc/x", "system directory /etc"},
		{"agent home", "path: /work", "path: /home/agent", "hide the agent's home"},
		{"overlap", "mode: clone}", "mode: clone}\n  - {source: ~/d, path: /work/data, mode: ro}", "overlaps"},
		{"reserved env", "GOFLAGS: -mod=mod", "HOME: /tmp", "reserved"},
		{"secret-looking env", "GOFLAGS: -mod=mod", "GH_TOKEN: x", "list it under secrets"},
		{"undefined secret", "secrets: [GITHUB_TOKEN]", "secrets: [NPM_TOKEN]", "NPM_TOKEN is not defined"},
		{"secret duplicated with harness", "secrets: [GITHUB_TOKEN]", "secrets: [ANTHROPIC_API_KEY]", "listed in both"},
		{"bad allowlist_extra", "harness: claude", "harness: claude\nallowlist_extra: [Example.COM]", "not a lowercase hostname"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if !strings.Contains(goodSandbox, tt.old) {
				t.Fatalf("goodSandbox no longer contains %q", tt.old)
			}
			s, err := ParseSandbox([]byte(strings.Replace(goodSandbox, tt.old, tt.new, 1)))
			if err == nil {
				_, err = s.Validate(g)
			}
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v\nwant containing %q", err, tt.want)
			}
		})
	}
}

// writeConfig makes a config dir from the examples' global file plus the
// given sandbox files.
func writeConfig(t *testing.T, sandboxes map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, SandboxesDir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, GlobalFile), []byte(readExampleGlobal(t)), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, body := range sandboxes {
		if err := os.WriteFile(filepath.Join(dir, SandboxesDir, name+".yaml"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestCrossSandboxRules(t *testing.T) {
	other := strings.Replace(goodSandbox, "name: s1", "name: s2", 1)
	_, _, err := Load(writeConfig(t, map[string]string{"s1": goodSandbox, "s2": other}))
	if err == nil || !strings.Contains(err.Error(), "also used by s1") {
		t.Errorf("duplicate IP: err = %v", err)
	}
	_, _, err = Load(writeConfig(t, map[string]string{"other": goodSandbox}))
	if err == nil || !strings.Contains(err.Error(), "must match the file name") {
		t.Errorf("name mismatch: err = %v", err)
	}
	_, _, err = Load(writeConfig(t, map[string]string{"s1": ""}))
	if err == nil || !strings.Contains(err.Error(), "empty") {
		t.Errorf("empty file: err = %v", err)
	}
}

func TestCheckFS(t *testing.T) {
	home := t.TempDir()
	mk := func(p string) {
		t.Helper()
		full := filepath.Join(home, p)
		if err := os.MkdirAll(full, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	mk("code/x/.git")
	mk("data")
	mk(".local/state/sandy/proxy")

	cfgDir := writeConfig(t, nil)
	c, _, err := Load(cfgDir)
	if err != nil {
		t.Fatal(err)
	}
	// Copy the image cloud-init files so the image check passes.
	for _, f := range []string{"base.yaml", "default.yaml", "codex.yaml"} {
		b, err := os.ReadFile(filepath.Join(examplesDir, "images", f)) //nolint:gosec // fixed test path
		if err != nil {
			t.Fatal(err)
		}
		mkdirWrite(t, filepath.Join(cfgDir, "images", f), b)
	}

	sb := func(mounts ...Mount) *Sandbox {
		return &Sandbox{Name: "s1", Mounts: mounts, File: filepath.Join(cfgDir, SandboxesDir, "s1.yaml")}
	}
	if err := c.CheckFS(sb(
		Mount{Source: "~/code/x", Path: "/work", Mode: ModeClone},
		Mount{Source: "~/data", Path: "/data", Mode: ModeRO},
	), home); err != nil {
		t.Fatalf("good mounts rejected: %v", err)
	}

	// A symlink to the config dir's parent, so the config sits inside the mount.
	link := filepath.Join(home, "sneaky")
	if err := os.Symlink(filepath.Dir(cfgDir), link); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name string
		m    Mount
		want string
	}{
		{"missing", Mount{Source: "~/nope", Path: "/work", Mode: ModeRW}, "no such file"},
		{"clone without git", Mount{Source: "~/data", Path: "/work", Mode: ModeClone}, "needs a git repository"},
		{"relative", Mount{Source: "code/x", Path: "/work", Mode: ModeRW}, "must be absolute"},
		{"whole home", Mount{Source: "~", Path: "/work", Mode: ModeRO}, "whole root or home"},
		{"config inside", Mount{Source: cfgDir, Path: "/work", Mode: ModeRO}, "contains sandy's config"},
		{"config via symlink", Mount{Source: "~/sneaky", Path: "/work", Mode: ModeRO}, "contains sandy's config"},
		{"state dir inside", Mount{Source: "~/.local", Path: "/work", Mode: ModeRW}, "contains sandy's config or state"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := c.CheckFS(sb(tt.m), home, filepath.Join(home, ".local/state/sandy"))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v\nwant containing %q", err, tt.want)
			}
		})
	}
}

func mkdirWrite(t *testing.T, p string, b []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, b, 0o600); err != nil { //nolint:gosec // path under t.TempDir()
		t.Fatal(err)
	}
}

func TestUnits(t *testing.T) {
	for in, want := range map[string]uint64{"512MiB": 512 << 20, "8GiB": 8 << 30, "1TB": 1e12, "0B": 0} {
		got, err := ParseByteSize(in)
		if err != nil || got.Bytes != want {
			t.Errorf("ParseByteSize(%q) = %d, %v; want %d", in, got.Bytes, err, want)
		}
	}
	for _, bad := range []string{"", "8", "8 GiB", "-1GiB", "8gib", "99999999999999999999TiB"} {
		if _, err := ParseByteSize(bad); err == nil {
			t.Errorf("ParseByteSize(%q) accepted", bad)
		}
	}
	if d, err := ParseDuration("2d"); err != nil || d.Hours() != 48 {
		t.Errorf("2d = %v, %v", d, err)
	}
	if _, err := ParseDuration("-1d"); err == nil {
		t.Error("-1d accepted")
	}
}
