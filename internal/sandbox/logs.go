package sandbox

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/jujhars13/llm-sandboxes/internal/env"
	"github.com/jujhars13/llm-sandboxes/internal/incusx"
)

// ProxySource returns what identifies a sandbox's lines in the shared proxy
// log: its static address on the bridge (set by sandy at create time) and
// when the instance was created, since a recreated sandbox reuses its IP.
// Works without the config.
func (m *Manager) ProxySource(ctx context.Context, name string) (string, time.Time, error) {
	inst, err := m.managedInstance(ctx, name)
	if errors.Is(err, incusx.ErrNotFound) {
		return "", time.Time{}, fmt.Errorf("sandbox %s doesn't exist: %w", name, incusx.ErrNotFound)
	}
	if err != nil {
		return "", time.Time{}, err
	}
	if ip := inst.Config[incusx.KeyIP]; ip != "" {
		return ip, inst.CreatedAt, nil
	}
	return "", time.Time{}, fmt.Errorf("%s has no %s; was it created by an older sandy?", name, incusx.KeyIP)
}

// AuditLog writes the guest's audit log to w: `ausearch --interpret --input-logs`
// once, or with follow the raw log via `tail -F` until ctx ends. Root execs
// get the base environment only. The host-side live stream is M2.
func (m *Manager) AuditLog(ctx context.Context, name string, w io.Writer, follow bool) error {
	if _, err := m.runningInstance(ctx, name, ""); err != nil {
		return err
	}
	cmd := ausearchCmd
	if follow {
		cmd = []string{"tail", "-n", "50", "-F", "/var/log/audit/audit.log"}
	}
	var stderr strings.Builder
	code, err := m.Incus.Exec(ctx, name, incusx.ExecSpec{Command: cmd, Env: env.Base(true, ""), Stdout: w, Stderr: &stderr})
	if follow && ctx.Err() != nil {
		return nil // interrupted
	}
	if err != nil {
		return err
	}
	// ausearch exits 1 when nothing matched: an empty log, not a failure.
	if !slices.Contains([]int{0, 1}, code) || (follow && code != 0) {
		return fmt.Errorf("%s exited %d: %s", cmd[0], code, strings.TrimSpace(stderr.String()))
	}
	return nil
}
