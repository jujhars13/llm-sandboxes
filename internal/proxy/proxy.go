// Package proxy runs sandy-proxy (smokescreen) as the `sandy` compose
// project (ADR 0006, ADR 0007): it renders the compose file, smokescreen
// config and ACL from config.yaml into the state directory, then starts or
// restarts the container so it serves them.
package proxy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/jujhars13/llm-sandboxes/assets"
	"github.com/jujhars13/llm-sandboxes/internal/config"
)

// NotCreated is the status of a proxy container that doesn't exist.
const NotCreated = "not created"

// Runner runs a command and returns its stdout. Replaceable in tests.
type Runner func(ctx context.Context, name string, args ...string) ([]byte, error)

// Proxy manages the sandy-proxy container.
type Proxy struct {
	Dir    string // where rendered files go: <state dir>/proxy
	Global *config.Global
	Log    io.Writer // progress lines; nil discards
	Run    Runner    // nil runs the real command
	Stream Streamer  // for `docker logs`; nil runs the real command
	// Dial checks the proxy is listening; nil uses net.Dialer.
	Dial func(ctx context.Context, network, addr string) (net.Conn, error)
	// ReadyTimeout bounds the wait for the listener after a start.
	ReadyTimeout time.Duration
}

// DefaultDir is the proxy directory under sandy's state directory.
func DefaultDir(stateDir string) string { return filepath.Join(stateDir, "proxy") }

func (p *Proxy) logf(format string, a ...any) {
	if p.Log != nil {
		_, _ = fmt.Fprintf(p.Log, format+"\n", a...)
	}
}

func (p *Proxy) docker(ctx context.Context, args ...string) ([]byte, error) {
	if p.Run != nil {
		return p.Run(ctx, "docker", args...)
	}
	return runCommand(ctx, "docker", args...)
}

func runCommand(ctx context.Context, name string, args ...string) ([]byte, error) {
	if _, err := exec.LookPath(name); err != nil {
		return nil, fmt.Errorf("%s not found: sandy-proxy needs Docker with the compose plugin", name)
	}
	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // fixed binary (docker), sandy's own args
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if strings.Contains(msg, "permission denied") && strings.Contains(msg, "docker.sock") {
			msg += " (are you in the docker group?)"
		}
		return out, fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, msg)
	}
	return out, nil
}

// Render writes the rendered files to Dir and returns the names of the
// ones whose content changed. Files are written atomically.
func (p *Proxy) Render() ([]string, error) {
	files, err := assets.Proxy(p.Global, p.Dir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(p.Dir, 0o700); err != nil {
		return nil, err
	}
	var changed []string
	for _, name := range slices.Sorted(maps.Keys(files)) {
		path := filepath.Join(p.Dir, name)
		if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, files[name]) { //nolint:gosec // sandy's state dir
			continue
		}
		// 0644: the files are bind-mounted into a container running as
		// another uid; the 0700 directory keeps other host users out.
		if err := writeAtomic(path, files[name], 0o644); err != nil {
			return nil, err
		}
		changed = append(changed, name)
	}
	return changed, nil
}

func writeAtomic(path string, b []byte, mode os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	if _, err := f.Write(b); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Chmod(mode); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// Status is the container's state ("running", "restarting", "exited", …)
// or NotCreated.
func (p *Proxy) Status(ctx context.Context) (string, error) {
	out, err := p.docker(ctx, "container", "inspect", "--format", "{{.State.Status}}", assets.ProxyContainer)
	if err != nil {
		if strings.Contains(err.Error(), "No such container") || strings.Contains(err.Error(), "no such container") {
			return NotCreated, nil
		}
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func (p *Proxy) compose(ctx context.Context, args ...string) error {
	base := []string{"compose", "--project-name", assets.ComposeProject, "--file", filepath.Join(p.Dir, assets.ComposeFile)}
	_, err := p.docker(ctx, append(base, args...)...)
	return err
}

// Up makes sure the proxy is running with the current config: it renders
// the files, runs `compose up -d` (which creates the container, or recreates
// it if the compose file changed), and restarts it if only the smokescreen
// config or ACL changed, since smokescreen has no reload (ADR 0006).
func (p *Proxy) Up(ctx context.Context) error {
	changed, err := p.Render()
	if err != nil {
		return err
	}
	before, err := p.Status(ctx)
	if err != nil {
		return err
	}
	if before == "running" && len(changed) == 0 {
		return nil
	}
	if before == NotCreated {
		p.logf("starting %s", assets.ProxyContainer)
	}
	if err := p.compose(ctx, "up", "--detach", "--quiet-pull"); err != nil {
		return err
	}
	if before == "running" && !slices.Contains(changed, assets.ComposeFile) {
		p.logf("restarting %s: %s changed", assets.ProxyContainer, strings.Join(changed, ", "))
		if _, err := p.docker(ctx, "container", "restart", assets.ProxyContainer); err != nil {
			return err
		}
	}
	return p.waitListening(ctx)
}

// Restart re-renders and always restarts the proxy (dropping open tunnels).
func (p *Proxy) Restart(ctx context.Context) error {
	if _, err := p.Render(); err != nil {
		return err
	}
	if err := p.compose(ctx, "up", "--detach", "--quiet-pull"); err != nil {
		return err
	}
	p.logf("restarting %s", assets.ProxyContainer)
	if _, err := p.docker(ctx, "container", "restart", assets.ProxyContainer); err != nil {
		return err
	}
	return p.waitListening(ctx)
}

// ErrNotListening means the container started but nothing accepted
// connections on the proxy address in time.
var ErrNotListening = errors.New("sandy-proxy is not listening")

// waitListening dials the proxy address until it accepts a connection.
// The image has no curl, so this is the health check (ADR 0007).
func (p *Proxy) waitListening(ctx context.Context) error {
	timeout := p.ReadyTimeout
	if timeout == 0 {
		timeout = 15 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	dial := p.Dial
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}
	addr := p.Global.Network.Proxy.String()
	var last error
	for {
		c, err := dial(ctx, "tcp", addr)
		if err == nil {
			_ = c.Close()
			return nil
		}
		last = err
		select {
		case <-ctx.Done():
			hint := ""
			if strings.Contains(last.Error(), "cannot assign") || strings.Contains(last.Error(), "refused") {
				hint = fmt.Sprintf(" (is the %s bridge up? see `docker logs %s`)", p.Global.Network.Bridge, assets.ProxyContainer)
			}
			return fmt.Errorf("%w on %s: %w%s", ErrNotListening, addr, last, hint)
		case <-time.After(200 * time.Millisecond):
		}
	}
}
