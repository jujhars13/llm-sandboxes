package env

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "rewrite golden files")

func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name+".golden")
	if *update {
		if err := os.WriteFile(path, []byte(got), 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path) //nolint:gosec // fixed test path
	if err != nil {
		t.Fatalf("%v (run go test ./internal/env -update to create it)", err)
	}
	if got != string(want) {
		t.Errorf("%s mismatch\n--- got\n%s--- want\n%s", name, got, want)
	}
}

func baseSpec() Spec {
	return Spec{
		Term:          "screen-256color",
		ProxyAddr:     "10.88.0.1:3128",
		Harness:       "claude",
		HarnessEnv:    map[string]string{"DISABLE_AUTOUPDATER": "1", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1"},
		SandboxEnv:    map[string]string{"GOFLAGS": "-mod=mod", "LANG": "en_GB.UTF-8"},
		HarnessSecret: []string{"ANTHROPIC_API_KEY"},
		SandboxSecret: []string{"GITHUB_TOKEN"},
	}
}

func TestBuildGolden(t *testing.T) {
	s := baseSpec()
	e, err := Build(s, map[string]string{"ANTHROPIC_API_KEY": "sk-test-anthropic", "GITHUB_TOKEN": "ghp_test"})
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "agent_full", Format(e))

	s.NoSecrets = true
	e, err = Build(s, nil)
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "agent_no_secrets", Format(e))

	golden(t, "root", Format(Base(true, "")))
}

func TestOverrideOrder(t *testing.T) {
	s := baseSpec()
	s.HarnessEnv = map[string]string{"PATH": "/harness", "X": "harness"}
	s.SandboxEnv = map[string]string{"X": "sandbox"}
	s.NoSecrets = true
	e, err := Build(s, nil)
	if err != nil {
		t.Fatal(err)
	}
	if e["PATH"] != "/harness" || e["X"] != "sandbox" {
		t.Errorf("PATH=%q X=%q; want harness PATH and sandbox X", e["PATH"], e["X"])
	}
}

func TestBuildRejects(t *testing.T) {
	tests := []struct {
		name    string
		mut     func(*Spec)
		secrets map[string]string
		want    string
	}{
		{"reserved HOME", func(s *Spec) { s.SandboxEnv = map[string]string{"HOME": "/tmp"} }, nil, "reserved"},
		{"proxy override", func(s *Spec) { s.HarnessEnv = map[string]string{"https_proxy": ""} }, nil, "reserved"},
		{"no_proxy bypass", func(s *Spec) { s.SandboxEnv = map[string]string{"NO_PROXY": "*"} }, nil, "reserved"},
		{"secret-looking", func(s *Spec) { s.SandboxEnv = map[string]string{"AWS_SECRET": "x"} }, nil, "list it under secrets"},
		{"secret-looking lower", func(s *Spec) { s.SandboxEnv = map[string]string{"my_api_key": "x"} }, nil, "list it under secrets"},
		{"bad name", func(s *Spec) { s.SandboxEnv = map[string]string{"1X": "x"} }, nil, "invalid variable name"},
		{"newline in name", func(s *Spec) { s.SandboxEnv = map[string]string{"A\nB": "x"} }, nil, "invalid variable name"},
		{"NUL in value", func(s *Spec) { s.SandboxEnv = map[string]string{"A": "x\x00y"} }, nil, "NUL"},
		{"secret twice", func(s *Spec) { s.SandboxSecret = []string{"ANTHROPIC_API_KEY"} }, map[string]string{"ANTHROPIC_API_KEY": "k"}, "listed in both"},
		{"missing value", func(*Spec) {}, map[string]string{"ANTHROPIC_API_KEY": "k"}, "GITHUB_TOKEN has no value"},
		{"unrequested value", func(s *Spec) { s.SandboxSecret = nil }, map[string]string{"ANTHROPIC_API_KEY": "k", "GITHUB_TOKEN": "t"}, "not requested"},
		{"secret clashes with env", func(s *Spec) { s.SandboxSecret = []string{"LANG"} }, map[string]string{"ANTHROPIC_API_KEY": "k", "LANG": "x"}, "clashes"},
		{"reserved secret", func(s *Spec) { s.SandboxSecret = []string{"HTTPS_PROXY"} }, map[string]string{"ANTHROPIC_API_KEY": "k", "HTTPS_PROXY": "x"}, "reserved"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := baseSpec()
			tt.mut(&s)
			_, err := Build(s, tt.secrets)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want containing %q", err, tt.want)
			}
		})
	}
}

func TestManifestHasNoSecretValues(t *testing.T) {
	m, err := NewManifest(baseSpec())
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "manifest", string(b)+"\n")
}
