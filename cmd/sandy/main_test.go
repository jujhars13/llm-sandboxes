package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/alecthomas/kong"

	"github.com/jujhars13/llm-sandboxes/internal/sandbox"
)

func parse(t *testing.T, args ...string) (*kong.Context, *bytes.Buffer) {
	t.Helper()
	var out bytes.Buffer
	var cli CLI
	parser, err := newParser(&cli, kong.Writers(&out, &out), kong.Exit(func(int) { t.Fatal("unexpected exit") }))
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := parser.Parse(args)
	if err != nil {
		t.Fatal(err)
	}
	return ctx, &out
}

func TestVersion(t *testing.T) {
	ctx, out := parse(t, "version")
	if err := ctx.Run(); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out.String(), "sandy dev") {
		t.Fatalf("unexpected output %q", out.String())
	}
}

func TestStubsReportNotImplemented(t *testing.T) {
	ctx, _ := parse(t, "verify", "proj1")
	if err := ctx.Run(); !errors.Is(err, errNotImplemented) {
		t.Fatalf("got %v, want errNotImplemented", err)
	}
}

func TestRunArgs(t *testing.T) {
	var cli CLI
	parser, err := newParser(&cli)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		args    []string
		harness string
		rest    []string
	}{
		{[]string{"run", "proj1"}, "", nil},
		{[]string{"run", "proj1", "pi"}, "pi", nil},
		{[]string{"run", "proj1", "codex", "--", "--model", "x"}, "codex", []string{"--model", "x"}},
		{[]string{"run", "proj1", "--", "--resume"}, "", []string{"--resume"}},
	}
	for _, c := range cases {
		cli = CLI{}
		if _, err := parser.Parse(c.args); err != nil {
			t.Fatalf("%v: %v", c.args, err)
		}
		harness, rest := cli.Run.split()
		if cli.Run.Name != "proj1" || harness != c.harness || !slices.Equal(rest, c.rest) {
			t.Errorf("%v: got harness %q args %q", c.args, harness, rest)
		}
	}
}

func TestPrintRows(t *testing.T) {
	var out bytes.Buffer
	err := printRows(&out, []sandbox.Row{
		{Name: "orphan", Status: "Stopped", IP: "10.88.0.40", Managed: true},
		{Name: "proj1", Status: "Running", IP: "10.88.0.21", Image: "sandy-default", Defined: true, Managed: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := "NAME    STATUS   IP          IMAGE\n" +
		"orphan  Stopped  10.88.0.40  (no sandbox file)\n" +
		"proj1   Running  10.88.0.21  sandy-default\n"
	if out.String() != want {
		t.Errorf("got\n%s\nwant\n%s", out.String(), want)
	}
}

func TestPrintNames(t *testing.T) {
	var out bytes.Buffer
	err := printNames(&out, []sandbox.Row{
		{Name: "orphan", Status: "Stopped", Managed: true},
		{Name: "planned", Status: "not created", Defined: true},
		{Name: "proj1", Status: "Running", Defined: true, Managed: true},
	})
	if err != nil || out.String() != "orphan\nproj1\n" {
		t.Errorf("got %q, %v", out.String(), err)
	}
}

func TestDownAndLsArgs(t *testing.T) {
	var cli CLI
	parser, err := newParser(&cli, kong.Exit(func(int) { t.Fatal("unexpected exit") }))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parser.Parse([]string{"down", "--force", "a", "b", "c"}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(cli.Down.Names, []string{"a", "b", "c"}) || !cli.Down.Force {
		t.Errorf("down = %+v", cli.Down)
	}
	if _, err := parser.Parse([]string{"ls", "-q"}); err != nil || !cli.Ls.Quiet {
		t.Errorf("ls -q: %+v, %v", cli.Ls, err)
	}
}

func TestSetupWritesHostFiles(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", "")
	ctx, out := parse(t, "--config", "../../examples/config", "setup")
	if err := ctx.Run(); err != nil {
		t.Fatal(err)
	}
	nft, err := os.ReadFile(filepath.Join(home, ".local/state/sandy/host/sandy.nft")) //nolint:gosec // test temp dir
	if err != nil || !strings.Contains(string(nft), `iifname "sandybr0"`) {
		t.Fatalf("sandy.nft: %v\n%s", err, nft)
	}
	if !strings.Contains(out.String(), "sudo systemctl restart sandy-nft") {
		t.Errorf("output:\n%s", out.String())
	}
}

func TestLoadWithoutConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	var buf bytes.Buffer

	// Default config missing: fine for ls/shell/down, an error for the rest.
	h, err := (&Globals{}).load(&buf, configOptional)
	if err != nil || h.cfg != nil {
		t.Errorf("optional: cfg=%v err=%v", h, err)
	}
	if _, err := (&Globals{}).load(&buf, configRequired); err == nil || !strings.Contains(err.Error(), "ls, shell and down work without it") {
		t.Errorf("required: err = %v", err)
	}
	// An explicitly named config must exist.
	if _, err := (&Globals{Config: filepath.Join(home, "nope")}).load(&buf, configOptional); err == nil {
		t.Error("explicit missing config: want an error")
	}
	// A broken config is an error even when optional.
	dir := filepath.Join(home, ".config", "sandy")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte("bogus: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := (&Globals{}).load(&buf, configOptional); err == nil {
		t.Error("broken default config: want an error")
	}
}
