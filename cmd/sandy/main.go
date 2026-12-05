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

// exitError carries a command's exit code (e.g. the harness's) back to main.
type exitError int

func (e exitError) Error() string { return fmt.Sprintf("exit status %d", int(e)) }

// Globals are flags shared by every command.
type Globals struct {
	Config string `help:"Config directory (default: $XDG_CONFIG_HOME/sandy or ~/.config/sandy)." type:"path" env:"SANDY_CONFIG" placeholder:"DIR"`
}

// CLI is the command surface from PLAN.md. Commands not wired up yet are
// stubs until their milestone lands.
type CLI struct {
	Globals

	Version VersionCmd `cmd:"" help:"Print version information."`

	Setup  SetupCmd `cmd:"" help:"Render the nft table and its systemd unit, and print the root commands to install them."`
	Doctor StubCmd  `cmd:"" help:"Read-only health checks."`
	Build  BuildCmd `cmd:"" help:"Build an image layer with cloud-init and publish it."`
	Up     UpCmd    `cmd:"" help:"Create and start a sandbox from its YAML definition."`
	Shell  ShellCmd `cmd:"" help:"Open a login shell as the agent user."`
	Run    RunCmd   `cmd:"" help:"Run the sandbox's harness (or another one)."`
	Logs   LogsCmd  `cmd:"" help:"Show a sandbox's proxy decisions, or its audit log."`
	Down   DownCmd  `cmd:"" help:"Collect logs, then delete one or more sandboxes."`
	Ls     LsCmd    `cmd:"" help:"List sandboxes."`
	Proxy  ProxyCmd `cmd:"" help:"Manage sandy-proxy, the egress proxy (smokescreen)."`
	Verify StubCmd  `cmd:"" help:"Run the security checklist inside a sandbox."`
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
		kong.Bind(&cli.Globals),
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
	err = ctx.Run()
	var code exitError
	if errors.As(err, &code) {
		os.Exit(int(code)) // the harness's own exit status, no extra message
	}
	parser.FatalIfErrorf(err)
}
