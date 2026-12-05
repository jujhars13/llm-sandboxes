// Package secrets reads secret values just before an exec (ADR 0010).
//
// Values are only returned, never logged or stored. Sources:
//   - file: must be a regular file owned by the current user with no group
//     or other permissions (0600 or stricter); one trailing newline is trimmed.
//   - keyring: "service/account", looked up in the freedesktop Secret Service
//     with `secret-tool lookup service <service> account <account>`. Store one with
//     `secret-tool store --label='sandy <account>' service <service> account <account>`.
package secrets

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"

	"github.com/jujhars13/llm-sandboxes/internal/config"
)

// Lookup runs a keyring lookup and returns the secret. Replaceable in tests.
type Lookup func(ctx context.Context, service, account string) ([]byte, error)

// Resolver resolves secret names to values.
type Resolver struct {
	Sources map[string]config.SecretSource
	Home    string // for ~ in file paths
	Keyring Lookup // nil means secret-tool
}

// Resolve returns a value for every name, or an error naming the first
// secret that couldn't be read. Errors never include secret values.
func (r Resolver) Resolve(ctx context.Context, names []string) (map[string]string, error) {
	out := make(map[string]string, len(names))
	for _, n := range names {
		src, ok := r.Sources[n]
		if !ok {
			return nil, fmt.Errorf("secret %s: not defined under secrets: in config.yaml", n)
		}
		var (
			v   []byte
			err error
		)
		switch {
		case src.File != "":
			v, err = readFile(config.ExpandHome(src.File, r.Home))
		case src.Keyring != "":
			v, err = r.keyring(ctx, src.Keyring)
		default:
			err = errors.New("no source (set keyring or file)")
		}
		if err != nil {
			return nil, fmt.Errorf("secret %s: %w", n, err)
		}
		v = bytes.TrimSuffix(bytes.TrimSuffix(v, []byte("\n")), []byte("\r"))
		if len(v) == 0 {
			return nil, fmt.Errorf("secret %s: empty value", n)
		}
		out[n] = string(v)
	}
	return out, nil
}

func readFile(path string) ([]byte, error) {
	f, err := os.Open(path) //nolint:gosec // path comes from the user's own config
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	if perm := fi.Mode().Perm(); perm&0o077 != 0 {
		return nil, fmt.Errorf("%s has mode %04o; it must be 0600 or stricter (chmod 600 %s)", path, perm, path)
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Getuid() {
		return nil, fmt.Errorf("%s is owned by uid %d, not you", path, st.Uid)
	}
	const maxSecret = 64 << 10
	buf := make([]byte, maxSecret+1)
	n, err := f.Read(buf)
	if err != nil && n == 0 {
		return nil, err
	}
	if n > maxSecret {
		return nil, fmt.Errorf("%s is larger than 64 KiB", path)
	}
	return buf[:n], nil
}

func (r Resolver) keyring(ctx context.Context, ref string) ([]byte, error) {
	service, account, ok := strings.Cut(ref, "/")
	if !ok || service == "" || account == "" {
		return nil, fmt.Errorf("keyring %q: want service/account", ref)
	}
	lookup := r.Keyring
	if lookup == nil {
		lookup = secretTool
	}
	v, err := lookup(ctx, service, account)
	if err != nil {
		return nil, fmt.Errorf("keyring %s: %w", ref, err)
	}
	return v, nil
}

func secretTool(ctx context.Context, service, account string) ([]byte, error) {
	path, err := exec.LookPath("secret-tool")
	if err != nil {
		return nil, errors.New("secret-tool not found (apt install libsecret-tools), or use a file: source")
	}
	// Only attribute names go in argv; the value comes back on stdout.
	cmd := exec.CommandContext(ctx, path, "lookup", "service", service, "account", account) //nolint:gosec // fixed binary, attribute args
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return nil, fmt.Errorf("secret-tool: %s", msg)
		}
		return nil, errors.New("not found in the keyring")
	}
	return out, nil
}
