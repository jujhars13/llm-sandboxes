// Package sandbox turns sandbox definitions into Incus instances and runs
// their lifecycle: up, exec (shell / run), down and list. Commands in
// cmd/sandy are thin wrappers over a Manager.
package sandbox

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/lxc/incus/v7/shared/api"

	"github.com/jujhars13/llm-sandboxes/internal/config"
	"github.com/jujhars13/llm-sandboxes/internal/env"
	"github.com/jujhars13/llm-sandboxes/internal/incusx"
)

// The agent's uid and gid in every image (ADR 0012); matches the host user,
// so files written to rw mounts come back owned by them.
const (
	AgentUID = 1000
	AgentGID = 1000
)

// WorkPath is the conventional main mount; execs start there if it's mounted.
const WorkPath = "/work"

// ErrNotManaged protects instances sandy didn't create (e.g. hand-made VMs
// that happen to share a name) from being changed or deleted.
var ErrNotManaged = errors.New("exists but was not created by sandy; refusing to touch it")

// SecretResolver returns values for secret names (see internal/secrets).
type SecretResolver interface {
	Resolve(ctx context.Context, names []string) (map[string]string, error)
}

// ProxyStarter makes sure the egress proxy is running (see internal/proxy).
type ProxyStarter interface {
	Up(ctx context.Context) error
}

// Manager runs sandbox lifecycles against one Incus server and one config.
type Manager struct {
	Incus    *incusx.Client
	Proxy    ProxyStarter // nil: don't manage the proxy (tests)
	Config   *config.Config
	Home     string         // host home, for ~ in mount sources
	Secrets  SecretResolver // nil: no secrets available
	StateDir string         // ~/.local/state/sandy
	Log      io.Writer      // progress lines; nil discards
	Now      func() time.Time
}

func (m *Manager) logf(format string, a ...any) {
	if m.Log != nil {
		_, _ = fmt.Fprintf(m.Log, format+"\n", a...)
	}
}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

// DefaultStateDir is $XDG_STATE_HOME/sandy, or ~/.local/state/sandy.
func DefaultStateDir(home string) string {
	if d := os.Getenv("XDG_STATE_HOME"); d != "" {
		return filepath.Join(d, "sandy")
	}
	return filepath.Join(home, ".local", "state", "sandy")
}

var slugRE = regexp.MustCompile(`[^a-z0-9]+`)

// DeviceName is the Incus device name for a mount at guest path p:
// "work" for /work, otherwise "m-" plus a slug of the path.
func DeviceName(p string) string {
	if p == WorkPath {
		return "work"
	}
	return "m-" + strings.Trim(slugRE.ReplaceAllString(strings.ToLower(p), "-"), "-")
}

// Spec builds the Incus instance for a sandbox. rootPool is the storage pool
// of the default profile's root disk.
func (m *Manager) Spec(s *config.Sandbox, rootPool string) (incusx.Spec, error) {
	g := m.Config.Global
	size, err := m.Config.SizeFor(s)
	if err != nil {
		return incusx.Spec{}, err
	}
	ip := s.IP.String()

	devices := incusx.Devices{
		"eth0": {"type": "nic", "network": g.Network.Bridge, "name": "eth0", "ipv4.address": ip},
	}
	if size.Disk.Raw != "" {
		devices["root"] = map[string]string{"type": "disk", "path": "/", "pool": rootPool, "size": size.Disk.Raw}
	}
	for i, mnt := range s.Mounts {
		if mnt.Mode == config.ModeClone {
			return incusx.Spec{}, fmt.Errorf("mounts[%d]: mode clone is not implemented yet (M3); use rw or ro for now", i)
		}
		src := mnt.SourcePath(m.Home)
		if resolved, err := filepath.EvalSymlinks(src); err == nil {
			src = resolved // share what the link points at, as CheckFS checked
		}
		dev := map[string]string{"type": "disk", "source": src, "path": mnt.Path, "io.bus": "virtiofs"}
		if mnt.Mode == config.ModeRO {
			dev["readonly"] = "true"
		}
		name := DeviceName(mnt.Path)
		if _, dup := devices[name]; dup {
			return incusx.Spec{}, fmt.Errorf("mounts[%d]: path %s maps to device %q, which is already used", i, mnt.Path, name)
		}
		devices[name] = dev
	}

	cfg := map[string]string{incusx.KeyIP: ip, incusx.KeyProxy: g.Network.Proxy.String()}
	if size.CPU > 0 {
		cfg["limits.cpu"] = strconv.Itoa(size.CPU)
	}
	if size.Memory.Raw != "" {
		cfg["limits.memory"] = size.Memory.Raw
	}
	if s.File != "" {
		cfg[incusx.KeyFile] = s.File
	}
	return incusx.Spec{
		Name:     s.Name,
		Image:    m.Config.ImageFor(s),
		Profiles: []string{"default"},
		Config:   cfg,
		Devices:  devices,
	}, nil
}

// managed returns the instance's status, ErrNotFound, or ErrNotManaged.
func (m *Manager) managed(ctx context.Context, name string) (string, error) {
	inst, err := m.managedInstance(ctx, name)
	if err != nil {
		return "", err
	}
	return inst.Status, nil
}

func (m *Manager) managedInstance(ctx context.Context, name string) (*api.Instance, error) {
	inst, err := m.Incus.Get(ctx, name)
	if err != nil {
		return nil, err
	}
	if inst.Config[incusx.KeyManaged] != "true" {
		return nil, fmt.Errorf("instance %s %w", name, ErrNotManaged)
	}
	return inst, nil
}

// runningInstance is managedInstance plus a friendly error unless it's running.
func (m *Manager) runningInstance(ctx context.Context, name, hint string) (*api.Instance, error) {
	inst, err := m.managedInstance(ctx, name)
	if errors.Is(err, incusx.ErrNotFound) {
		return nil, fmt.Errorf("sandbox %s doesn't exist%s", name, hint)
	}
	if err != nil {
		return nil, err
	}
	if inst.Status != "Running" {
		return nil, fmt.Errorf("sandbox %s is %s%s", name, strings.ToLower(inst.Status), hint)
	}
	return inst, nil
}

// defined returns the sandbox's definition, if there is a config with a
// file for it. ls, shell and down work without one, from Incus alone.
func (m *Manager) defined(name string) (*config.Sandbox, bool) {
	if m.Config == nil {
		return nil, false
	}
	s, ok := m.Config.Sandboxes[name]
	return s, ok
}

// Up creates the sandbox if needed, starts it and waits for the guest agent.
func (m *Manager) Up(ctx context.Context, name string) error {
	s, err := m.Config.Sandbox(name)
	if err != nil {
		return err
	}
	if err := m.Config.CheckFS(s, m.Home, m.StateDir); err != nil {
		return err
	}
	// Without the proxy the sandbox has no egress at all; start it first so
	// a broken proxy fails here, not halfway through a harness install.
	if m.Proxy != nil {
		if err := m.Proxy.Up(ctx); err != nil {
			return fmt.Errorf("proxy: %w", err)
		}
	}

	status, err := m.managed(ctx, name)
	switch {
	case errors.Is(err, incusx.ErrNotFound):
		pool, err := m.Incus.RootPool(ctx)
		if err != nil {
			return err
		}
		spec, err := m.Spec(s, pool)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		m.logf("creating %s from %s (%s)", name, spec.Image, s.IP)
		if err := m.Incus.Create(ctx, spec); err != nil {
			return err
		}
	case err != nil:
		return err
	case status == "Running":
		m.logf("%s is already running", name)
		return nil
	default:
		m.logf("%s exists (%s); starting it with its existing definition", name, status)
	}

	m.logf("starting %s", name)
	if err := m.Incus.Start(ctx, name); err != nil {
		return err
	}
	m.logf("waiting for the guest agent")
	if err := m.Incus.WaitReady(ctx, name); err != nil {
		return err
	}
	if err := m.Incus.SetConfig(ctx, name, map[string]string{
		incusx.KeyStarted: m.now().UTC().Format(time.RFC3339),
	}); err != nil {
		return err
	}
	m.logf("up: %s", name)
	return nil
}

// ExecOptions control one agent exec.
type ExecOptions struct {
	Harness   string   // "" = the sandbox's own harness
	Args      []string // appended to the harness command
	Command   []string // instead of the harness command (sandy shell)
	NoSecrets bool     // drop layer 5 (sandy shell --no-secrets)
	Term      string   // host TERM

	Stdin          io.Reader
	Stdout, Stderr io.Writer
	Interactive    bool
	Size           incusx.WindowSize
	Resize         <-chan incusx.WindowSize
}

// Exec runs a harness (or Command) as the agent user and returns its exit code.
//
// Without a sandbox file (no config, or the file was removed), a Command
// (sandy shell) still runs, from Incus alone: base and proxy environment
// only, no harness or sandbox env and no secrets. Harness runs need the file.
func (m *Manager) Exec(ctx context.Context, name string, o ExecOptions) (int, error) {
	s, ok := m.defined(name)
	if !ok {
		if len(o.Command) == 0 {
			return -1, fmt.Errorf("no sandbox file for %s, so no harness to run; `sandy shell %s` works without one", name, name)
		}
		return m.execWithoutConfig(ctx, name, o)
	}
	hname := o.Harness
	if hname == "" {
		hname = s.Harness
	}
	h, ok := m.Config.Global.Harnesses[hname]
	if !ok {
		return -1, fmt.Errorf("unknown harness %q", hname)
	}

	if _, err := m.runningInstance(ctx, name, fmt.Sprintf("; run `sandy up %s` first", name)); err != nil {
		return -1, err
	}

	spec := env.Spec{
		Term:          o.Term,
		ProxyAddr:     m.Config.Global.Network.Proxy.String(),
		Harness:       hname,
		HarnessEnv:    h.Env,
		SandboxEnv:    s.Env,
		HarnessSecret: h.Secrets,
		SandboxSecret: s.Secrets,
		NoSecrets:     o.NoSecrets,
	}
	names, err := spec.SecretNames()
	if err != nil {
		return -1, err
	}
	values := map[string]string{}
	if len(names) > 0 {
		if m.Secrets == nil {
			return -1, errors.New("secrets are needed but no secret source is configured")
		}
		if values, err = m.Secrets.Resolve(ctx, names); err != nil {
			return -1, err
		}
	}
	vars, err := env.Build(spec, values)
	if err != nil {
		return -1, err
	}

	cmd := o.Command
	if len(cmd) == 0 {
		cmd = append(append([]string{}, h.Cmd...), o.Args...)
	}
	return m.Incus.Exec(ctx, name, incusx.ExecSpec{
		Command:     cmd,
		Env:         vars,
		User:        AgentUID,
		Group:       AgentGID,
		Cwd:         cwdFor(s),
		Stdin:       o.Stdin,
		Stdout:      o.Stdout,
		Stderr:      o.Stderr,
		Interactive: o.Interactive,
		Size:        o.Size,
		Resize:      o.Resize,
	})
}

func (m *Manager) execWithoutConfig(ctx context.Context, name string, o ExecOptions) (int, error) {
	inst, err := m.runningInstance(ctx, name, "")
	if err != nil {
		return -1, err
	}
	m.logf("no sandbox file for %s: shell without sandbox env or secrets", name)
	vars, err := env.Build(env.Spec{Term: o.Term, ProxyAddr: inst.Config[incusx.KeyProxy], NoSecrets: true}, nil)
	if err != nil {
		return -1, err
	}
	cwd := env.AgentHome
	if _, ok := inst.Devices[DeviceName(WorkPath)]; ok {
		cwd = WorkPath
	}
	return m.Incus.Exec(ctx, name, incusx.ExecSpec{
		Command: o.Command, Env: vars, User: AgentUID, Group: AgentGID, Cwd: cwd,
		Stdin: o.Stdin, Stdout: o.Stdout, Stderr: o.Stderr,
		Interactive: o.Interactive, Size: o.Size, Resize: o.Resize,
	})
}

func cwdFor(s *config.Sandbox) string {
	for _, mnt := range s.Mounts {
		if mnt.Path == WorkPath {
			return WorkPath
		}
	}
	return env.AgentHome
}
