package secrets

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jujhars13/llm-sandboxes/internal/config"
)

func writeSecret(t *testing.T, name, value string, mode os.FileMode) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(value), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil { // umask may have narrowed it
		t.Fatal(err)
	}
	return p
}

func TestResolveFileAndKeyring(t *testing.T) {
	file := writeSecret(t, "anthropic", "sk-ant-123\n", 0o600)
	var asked []string
	r := Resolver{
		Sources: map[string]config.SecretSource{
			"ANTHROPIC_API_KEY": {File: file},
			"OPENAI_API_KEY":    {Keyring: "sandy/openai"},
		},
		Keyring: func(_ context.Context, service, account string) ([]byte, error) {
			asked = append(asked, service+"|"+account)
			return []byte("sk-oai-456"), nil
		},
	}
	got, err := r.Resolve(context.Background(), []string{"ANTHROPIC_API_KEY", "OPENAI_API_KEY"})
	if err != nil {
		t.Fatal(err)
	}
	if got["ANTHROPIC_API_KEY"] != "sk-ant-123" || got["OPENAI_API_KEY"] != "sk-oai-456" {
		t.Errorf("got %v", got)
	}
	if len(asked) != 1 || asked[0] != "sandy|openai" {
		t.Errorf("keyring lookups = %v", asked)
	}
}

func TestResolveTildeInFilePath(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".config/sandy/secrets"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".config/sandy/secrets/k"), []byte("v"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := Resolver{Home: home, Sources: map[string]config.SecretSource{"K_KEY": {File: "~/.config/sandy/secrets/k"}}}
	got, err := r.Resolve(context.Background(), []string{"K_KEY"})
	if err != nil || got["K_KEY"] != "v" {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestResolveRejectsLooseFileMode(t *testing.T) {
	file := writeSecret(t, "k", "sk-secret-value", 0o644)
	r := Resolver{Sources: map[string]config.SecretSource{"K_KEY": {File: file}}}
	_, err := r.Resolve(context.Background(), []string{"K_KEY"})
	if err == nil || !strings.Contains(err.Error(), "0600") {
		t.Fatalf("err = %v, want a mode error", err)
	}
	if strings.Contains(err.Error(), "sk-secret-value") {
		t.Fatal("error leaks the secret value")
	}
}

func TestResolveErrors(t *testing.T) {
	empty := writeSecret(t, "empty", "\n", 0o600)
	r := Resolver{
		Sources: map[string]config.SecretSource{
			"EMPTY_KEY":   {File: empty},
			"MISSING_KEY": {File: filepath.Join(t.TempDir(), "nope")},
			"BAD_REF_KEY": {Keyring: "noslash"},
			"LOCKED_KEY":  {Keyring: "sandy/locked"},
		},
		Keyring: func(context.Context, string, string) ([]byte, error) { return nil, errors.New("locked") },
	}
	for _, name := range []string{"EMPTY_KEY", "MISSING_KEY", "BAD_REF_KEY", "LOCKED_KEY", "UNDEFINED_KEY"} {
		if _, err := r.Resolve(context.Background(), []string{name}); err == nil {
			t.Errorf("%s: want an error", name)
		} else if !strings.Contains(err.Error(), name) {
			t.Errorf("%s: error %q should name the secret", name, err)
		}
	}
}

func TestResolveNothing(t *testing.T) {
	got, err := Resolver{}.Resolve(context.Background(), nil)
	if err != nil || len(got) != 0 {
		t.Fatalf("got %v, %v", got, err)
	}
}
