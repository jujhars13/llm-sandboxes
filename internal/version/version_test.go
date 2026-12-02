package version

import "testing"

func TestString(t *testing.T) {
	Version, Commit, Date = "v1.2.3", "abc123", "2026-12-02"
	t.Cleanup(func() { Version, Commit, Date = "dev", "none", "unknown" })

	want := "sandy v1.2.3 (commit abc123, built 2026-12-02)"
	if got := String(); got != want {
		t.Fatalf("String() = %q, want %q", got, want)
	}
}
