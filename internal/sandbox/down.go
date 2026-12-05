package sandbox

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/jujhars13/llm-sandboxes/internal/env"
	"github.com/jujhars13/llm-sandboxes/internal/incusx"
)

// Down collects what can be collected from the sandbox into a log directory,
// then deletes it. If collection fails it refuses to delete unless force is
// set, so a teardown never silently loses the audit trail.
//
// M1 collects the guest audit log only; the full bundle (proxy log,
// manifest, workdir diff, recordings) is M2.
func (m *Manager) Down(ctx context.Context, name string, force bool) (string, error) {
	status, err := m.managed(ctx, name)
	if err != nil {
		return "", err
	}

	dir := filepath.Join(m.StateDir, "logs", name, m.now().UTC().Format("20060102T150405Z"))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}

	var problems []error
	if status != "Running" {
		problems = append(problems, fmt.Errorf("%s is %s, so its audit log can't be read", name, strings.ToLower(status)))
	} else if err := m.collectAudit(ctx, name, filepath.Join(dir, "audit.txt")); err != nil {
		problems = append(problems, err)
	}

	if err := errors.Join(problems...); err != nil {
		if !force {
			return dir, fmt.Errorf("collecting logs: %w\nnot deleting %s; rerun with --force to delete anyway", err, name)
		}
		m.logf("warning: %v (deleting anyway: --force)", err)
	}

	m.logf("deleting %s", name)
	if err := m.Incus.Delete(ctx, name); err != nil {
		return dir, err
	}
	return dir, nil
}

// collectAudit writes `ausearch -i` from the guest (as root) to path.
func (m *Manager) collectAudit(ctx context.Context, name, path string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600) //nolint:gosec // path is under sandy's state dir
	if err != nil {
		return err
	}
	var stderr strings.Builder
	code, err := m.Incus.Exec(ctx, name, incusx.ExecSpec{
		Command: ausearchCmd,
		Env:     env.Base(true, ""),
		Stdout:  f,
		Stderr:  &stderr,
	})
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("audit log: %w", err)
	}
	// Exit 1 means no matches. sandy's audit rules log every execve, including
	// this ausearch, so an empty result means collection is broken (e.g.
	// ausearch reading stdin instead of the logs), not a quiet sandbox.
	if code == 1 {
		return errors.New("audit log: ausearch found no events; is auditd running with sandy's rules?")
	}
	if code != 0 {
		return fmt.Errorf("audit log: ausearch exited %d: %s", code, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// ausearchCmd prints the whole guest audit log, interpreted. --input-logs
// is required: without a terminal on stdin (as over exec), ausearch reads
// stdin instead of the log files and finds nothing.
var ausearchCmd = []string{"ausearch", "--interpret", "--input-logs"}

// Row is one line of `sandy ls`.
type Row struct {
	Name    string
	Status  string // Running, Stopped, … or "not created"
	IP      string // live address, else the configured one
	Image   string
	Defined bool // has a sandbox file
	Managed bool // instance exists and was created by sandy
}

// List joins sandbox files with sandy-managed instances. Instances without
// a file (e.g. the file was deleted) are listed too, so they can be cleaned up.
func (m *Manager) List(ctx context.Context) ([]Row, error) {
	insts, err := m.Incus.List(ctx, true)
	if err != nil {
		return nil, err
	}
	byName := map[string]incusx.Instance{}
	for _, i := range insts {
		byName[i.Name] = i
	}
	var rows []Row
	var names []string
	if m.Config != nil { // without a config, only the instances are listed
		names = m.Config.SandboxNames()
	}
	for _, name := range names {
		s := m.Config.Sandboxes[name]
		r := Row{Name: name, Status: "not created", IP: s.IP.String(), Image: m.Config.ImageFor(s), Defined: true}
		if i, ok := byName[name]; ok {
			r.Status, r.Managed = i.Status, true
			if i.IPv4 != "" {
				r.IP = i.IPv4
			}
			delete(byName, name)
		}
		rows = append(rows, r)
	}
	for _, i := range insts {
		if _, left := byName[i.Name]; !left {
			continue
		}
		ip := i.IPv4
		if ip == "" {
			ip = i.Config[incusx.KeyIP]
		}
		rows = append(rows, Row{Name: i.Name, Status: i.Status, IP: ip, Managed: true})
	}
	slices.SortFunc(rows, func(a, b Row) int { return strings.Compare(a.Name, b.Name) })
	return rows, nil
}
