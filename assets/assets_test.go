package assets

import (
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jujhars13/llm-sandboxes/internal/config"
)

var update = flag.Bool("update", false, "rewrite golden files")

func exampleGlobal(t *testing.T) *config.Global {
	t.Helper()
	b, err := os.ReadFile("../examples/config/config.yaml")
	if err != nil {
		t.Fatal(err)
	}
	g, err := config.ParseGlobal(b)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func golden(t *testing.T, name string, got []byte) {
	t.Helper()
	p := filepath.Join("testdata", name+".golden")
	if *update {
		if err := os.WriteFile(p, got, 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(p) //nolint:gosec // test fixture
	if err != nil {
		t.Fatalf("%v (run go test ./assets -update)", err)
	}
	if string(got) != string(want) {
		t.Errorf("%s differs from %s (run go test ./assets -update and review the diff):\n%s", name, p, got)
	}
}

func TestProxyGolden(t *testing.T) {
	files, err := Proxy(exampleGlobal(t), "/home/u/.local/state/sandy/proxy")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 3 {
		t.Fatalf("got %d files", len(files))
	}
	for name, b := range files {
		golden(t, name, b)
	}
}

func TestHostGolden(t *testing.T) {
	files, err := Host(exampleGlobal(t))
	if err != nil {
		t.Fatal(err)
	}
	for name, b := range files {
		golden(t, name, b)
	}
}

func TestProxyRejects(t *testing.T) {
	g := exampleGlobal(t)
	if _, err := Proxy(g, "relative/dir"); err == nil {
		t.Error("relative dir: want an error")
	}
	g.Allowlist = append(g.Allowlist, "evil.com\n    - \"*\"")
	if _, err := Proxy(g, "/x"); err == nil || !strings.Contains(err.Error(), "allowlist") {
		t.Errorf("injected allowlist entry: err = %v", err)
	}
}

// TestNFTSyntax checks the table with `nft -c` in a throwaway user+net
// namespace, where it needs no root. Skipped if that isn't possible here.
func TestNFTSyntax(t *testing.T) {
	files, err := Host(exampleGlobal(t))
	if err != nil {
		t.Fatal(err)
	}
	nft, err := exec.LookPath("nft")
	if err != nil {
		t.Skip("nft not installed")
	}
	p := filepath.Join(t.TempDir(), NFTFile)
	if err := os.WriteFile(p, files[NFTFile], 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("unshare", "-rn", nft, "-c", "-f", p).CombinedOutput() //nolint:gosec // test
	if err != nil {
		if strings.Contains(string(out), "Operation not permitted") || strings.Contains(string(out), "unshare failed") {
			t.Skipf("no unprivileged namespaces: %s", out)
		}
		t.Fatalf("nft -c: %v\n%s", err, out)
	}
}
