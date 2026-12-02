// Command sandy runs LLM coding harnesses inside locked-down Incus VMs.
package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/alecthomas/kong"

	"github.com/jujhars13/llm-sandboxes/internal/version"
)

var errNotImplemented = errors.New("not implemented yet")

// CLI is the command surface from PLAN.md. Commands other than version are
// stubs until their milestone lands.
type CLI struct {
	Version VersionCmd `cmd:"" help:"Print version information."`

	Setup  StubCmd `cmd:"" help:"Idempotent root setup: nft table, systemd unit."`
	Doctor StubCmd `cmd:"" help:"Read-only health checks."`
	Build  StubCmd `cmd:"" help:"Build and publish a golden image."`
	Up     StubCmd `cmd:"" help:"Create and start a sandbox from its YAML definition."`
	Shell  StubCmd `cmd:"" help:"Open a recorded shell as the agent user."`
	Run    StubCmd `cmd:"" help:"Run the configured harness, recorded."`
	Logs   StubCmd `cmd:"" help:"Show proxy and audit logs."`
	Down   StubCmd `cmd:"" help:"Collect the bundle, then delete the sandbox."`
	Ls     StubCmd `cmd:"" help:"List sandboxes."`
	Verify StubCmd `cmd:"" help:"Run the security checklist inside a sandbox."`
}

// VersionCmd prints build metadata.
type VersionCmd struct{}

// Run implements the version command.
func (VersionCmd) Run(k *kong.Context) error {
	_, err := fmt.Fprintln(k.Stdout, version.String())
	return err
}

// StubCmd is a placeholder for a command that isn't built yet.
type StubCmd struct {
	Args []string `arg:"" optional:"" passthrough:""`
}

// Run implements a not-yet-built command.
func (StubCmd) Run(k *kong.Context) error {
	return fmt.Errorf("%s: %w", k.Command(), errNotImplemented)
}

func newParser(cli *CLI, opts ...kong.Option) (*kong.Kong, error) {
	opts = append([]kong.Option{
		kong.Name("sandy"),
		kong.Description("Run LLM coding harnesses inside locked-down Incus VMs."),
		kong.UsageOnError(),
	}, opts...)
	return kong.New(cli, opts...)
}

func main() {
	var cli CLI
	parser, err := newParser(&cli)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	ctx, err := parser.Parse(os.Args[1:])
	parser.FatalIfErrorf(err)
	parser.FatalIfErrorf(ctx.Run())
}
