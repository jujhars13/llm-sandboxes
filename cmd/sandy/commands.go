package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/alecthomas/kong"

	"github.com/jujhars13/llm-sandboxes/internal/config"
	"github.com/jujhars13/llm-sandboxes/internal/incusx"
	"github.com/jujhars13/llm-sandboxes/internal/proxy"
	"github.com/jujhars13/llm-sandboxes/internal/sandbox"
	"github.com/jujhars13/llm-sandboxes/internal/secrets"
	"github.com/jujhars13/llm-sandboxes/internal/term"
)

// Whether a command needs the config. ls, shell and down work from Incus
// alone when the default config doesn't exist.
const (
	configRequired = true
	configOptional = false
)

// hostEnv is what every command needs: the loaded config and host paths.
type hostEnv struct {
	cfg      *config.Config // nil: no config (only for configOptional commands)
	home     string
	stateDir string
}

// load reads and validates the config. Warnings go to stderr. If required
// is false and the default config doesn't exist, cfg is nil; a config named
// with --config or SANDY_CONFIG must always exist.
func (g *Globals) load(stderr io.Writer, required bool) (*hostEnv, error) {
	dir := g.Config
	explicit := dir != ""
	if !explicit {
		d, err := config.DefaultDir()
		if err != nil {
			return nil, err
		}
		dir = d
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	cfg, warnings, err := config.Load(dir)
	for _, w := range warnings {
		_, _ = fmt.Fprintln(stderr, "warning:", w)
	}
	if err != nil && !required && !explicit && errors.Is(err, fs.ErrNotExist) {
		return &hostEnv{home: home, stateDir: sandbox.DefaultStateDir(home)}, nil
	}
	if err != nil && !explicit && errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("no config in %s: this command needs one (start from examples/config, or pass --config DIR); ls, shell and down work without it", dir)
	}
	if err != nil {
		return nil, fmt.Errorf("config %s: %w", dir, err)
	}
	return &hostEnv{cfg: cfg, home: home, stateDir: sandbox.DefaultStateDir(home)}, nil
}

func (h *hostEnv) proxy(stderr io.Writer) *proxy.Proxy {
	return &proxy.Proxy{Dir: proxy.DefaultDir(h.stateDir), Global: h.cfg.Global, Log: stderr}
}

// manager loads the config, connects to Incus and returns a Manager.
func (g *Globals) manager(stderr io.Writer, required bool) (*sandbox.Manager, error) {
	h, err := g.load(stderr, required)
	if err != nil {
		return nil, err
	}
	c, err := incusx.Connect()
	if err != nil {
		return nil, err
	}
	m := &sandbox.Manager{
		Incus:    c,
		Config:   h.cfg,
		Home:     h.home,
		StateDir: h.stateDir,
		Log:      stderr,
	}
	if h.cfg != nil {
		m.Proxy = h.proxy(stderr)
		m.Secrets = secrets.Resolver{Sources: h.cfg.Global.Secrets, Home: h.home}
	}
	return m, nil
}

// UpCmd creates and starts a sandbox.
type UpCmd struct {
	Name string `arg:"" help:"Sandbox name (sandboxes/<name>.yaml)."`
}

// Run implements up.
func (c UpCmd) Run(g *Globals, k *kong.Context) error {
	m, err := g.manager(k.Stderr, configRequired)
	if err != nil {
		return err
	}
	return m.Up(context.Background(), c.Name)
}

// ShellCmd opens a login shell as the agent.
type ShellCmd struct {
	Name      string `arg:"" help:"Sandbox name."`
	NoSecrets bool   `help:"Don't put the harness's secrets in the shell's environment."`
}

// Run implements shell.
func (c ShellCmd) Run(g *Globals, k *kong.Context) error {
	return execIn(g, k, c.Name, configOptional, sandbox.ExecOptions{Command: []string{"bash", "-l"}, NoSecrets: c.NoSecrets})
}

// RunCmd runs a harness.
type RunCmd struct {
	Name    string   `arg:"" help:"Sandbox name."`
	Harness string   `arg:"" optional:"" help:"Harness from config.yaml (default: the sandbox's own)."`
	Args    []string `arg:"" optional:"" passthrough:"" help:"Arguments for the harness, after --."`
}

// Run implements run.
func (c RunCmd) Run(g *Globals, k *kong.Context) error {
	harness, args := c.split()
	return execIn(g, k, c.Name, configRequired, sandbox.ExecOptions{Harness: harness, Args: args})
}

// split returns the harness and its arguments. Kong drops the "--" when no
// harness is given, so `run p -- --resume` arrives as Harness "--resume";
// harness names never start with "-", so such a value is the first argument.
// When a harness is given, kong keeps the "--" in Args.
func (c RunCmd) split() (string, []string) {
	harness, args := c.Harness, c.Args
	if strings.HasPrefix(harness, "-") {
		return "", append([]string{harness}, args...)
	}
	if len(args) > 0 && args[0] == "--" {
		args = args[1:]
	}
	return harness, args
}

// execIn runs an agent exec on the host terminal: raw mode, a PTY and live
// resizes when stdin and stdout are terminals, plain pipes otherwise.
func execIn(g *Globals, k *kong.Context, name string, required bool, o sandbox.ExecOptions) error {
	m, err := g.manager(k.Stderr, required)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	o.Term = os.Getenv("TERM")
	o.Stdin, o.Stdout, o.Stderr = os.Stdin, os.Stdout, os.Stderr
	if term.IsTerminal(os.Stdin) && term.IsTerminal(os.Stdout) {
		restore, err := term.MakeRaw(os.Stdin)
		if err != nil {
			return err
		}
		defer restore()
		o.Interactive = true
		o.Size = term.Size(os.Stdout)
		o.Resize = term.WatchResize(ctx, os.Stdout)
	}

	code, err := m.Exec(ctx, name, o)
	if err != nil {
		return err
	}
	if code != 0 {
		return exitError(code)
	}
	return nil
}

// DownCmd collects logs and deletes sandboxes.
type DownCmd struct {
	Names []string `arg:"" name:"name" help:"Sandbox names (e.g. sandy down $(sandy ls -q))."`
	Force bool     `help:"Delete even if log collection fails."`
}

// Run implements down.
func (c DownCmd) Run(g *Globals, k *kong.Context) error {
	m, err := g.manager(k.Stderr, configOptional)
	if err != nil {
		return err
	}
	// Like docker rm: go through every name, report each failure, and fail
	// overall if any did.
	var failed []string
	for _, name := range c.Names {
		dir, err := m.Down(context.Background(), name, c.Force)
		if err != nil {
			_, _ = fmt.Fprintf(k.Stderr, "down %s: %v\n", name, err)
			failed = append(failed, name)
			continue
		}
		_, _ = fmt.Fprintf(k.Stdout, "down: %s  logs -> %s\n", name, dir)
	}
	if len(failed) > 0 {
		return fmt.Errorf("not deleted: %s", strings.Join(failed, " "))
	}
	return nil
}

// LsCmd lists sandboxes.
type LsCmd struct {
	Quiet bool `short:"q" help:"Only print the names of sandboxes that exist, one per line."`
}

// Run implements ls.
func (c LsCmd) Run(g *Globals, k *kong.Context) error {
	m, err := g.manager(k.Stderr, configOptional)
	if err != nil {
		return err
	}
	rows, err := m.List(context.Background())
	if err != nil {
		return err
	}
	if c.Quiet {
		return printNames(k.Stdout, rows)
	}
	return printRows(k.Stdout, rows)
}

// printNames prints the names of sandboxes that exist as instances, for
// piping into down or shell. Defined but not created ones are left out.
func printNames(w io.Writer, rows []sandbox.Row) error {
	for _, r := range rows {
		if !r.Managed {
			continue
		}
		if _, err := fmt.Fprintln(w, r.Name); err != nil {
			return err
		}
	}
	return nil
}

func printRows(w io.Writer, rows []sandbox.Row) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "NAME\tSTATUS\tIP\tIMAGE")
	for _, r := range rows {
		img := r.Image
		if !r.Defined {
			img = "(no sandbox file)"
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", r.Name, r.Status, r.IP, img)
	}
	return tw.Flush()
}

// BuildCmd builds one image layer.
type BuildCmd struct {
	Image      string `arg:"" help:"Image name from images: in config.yaml (e.g. sandy-base)."`
	KeepFailed bool   `help:"Keep the build VM if the build fails, to debug it."`
}

// Run implements build.
func (c BuildCmd) Run(g *Globals, k *kong.Context) error {
	m, err := g.manager(k.Stderr, configRequired)
	if err != nil {
		return err
	}
	res, err := m.Build(context.Background(), c.Image, sandbox.BuildOptions{KeepFailed: c.KeepFailed})
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(k.Stdout, "%s -> %s (%.12s)\nlogs: %s\n", res.Alias, res.Dated, res.Fingerprint, res.LogDir)
	return err
}

// LogsCmd shows a sandbox's proxy decisions or guest audit log.
type LogsCmd struct {
	Name   string `arg:"" help:"Sandbox name."`
	Follow bool   `short:"f" help:"Keep printing new lines until interrupted."`
	Since  string `help:"Proxy log only: start from this age or time (e.g. 10m, 2026-12-05T10:00:00). Default: when the sandbox was created." placeholder:"WHEN"`
	JSON   bool   `help:"Proxy log only: print smokescreen's JSON lines unchanged."`
	Audit  bool   `help:"Show the guest audit log (ausearch -i; raw with -f) instead of the proxy log."`
}

// Run implements logs.
func (c LogsCmd) Run(g *Globals, k *kong.Context) error {
	if c.Audit && (c.Since != "" || c.JSON) {
		return errors.New("--since and --json apply to the proxy log, not --audit")
	}
	m, err := g.manager(k.Stderr, configOptional)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if c.Audit {
		return m.AuditLog(ctx, c.Name, k.Stdout, c.Follow)
	}
	ip, created, err := m.ProxySource(ctx, c.Name)
	if err != nil {
		return err
	}
	// A recreated sandbox reuses its IP, so by default start from when this
	// one was created rather than show its predecessors' requests.
	since := c.Since
	if since == "" && !created.IsZero() {
		since = created.UTC().Format(time.RFC3339)
	}
	p := &proxy.Proxy{Log: k.Stderr}
	return p.Logs(ctx, k.Stdout, ip, proxy.LogOptions{Follow: c.Follow, Since: since, Raw: c.JSON})
}
