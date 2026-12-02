// Package version holds build metadata, set at link time by goreleaser or the justfile.
package version

import "fmt"

// Set with -ldflags "-X github.com/jujhars13/llm-sandboxes/internal/version.Version=..." etc.
var (
	Version = "dev"
	Commit  = "none"
	Date    = "unknown"
)

// String returns a one-line description of the build.
func String() string {
	return fmt.Sprintf("sandy %s (commit %s, built %s)", Version, Commit, Date)
}
