// Package env builds the environment sent with every Incus exec (ADR 0014).
//
// Layers, later overriding earlier:
//
//  1. base: fixed by sandy (HOME, USER, LOGNAME, SHELL, PATH, LANG, TERM)
//  2. proxy: HTTP(S)_PROXY and NO_PROXY, both cases
//  3. harness: harnesses.<h>.env from the global config
//  4. sandbox: env: from the sandbox file
//  5. secrets: values resolved just before the exec
//
// Layers 3 and 4 may override only PATH, LANG and TERM from layer 1, and may
// never set reserved or secret-looking names. Root execs get layer 1 only.
package env

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// Agent identity inside every sandbox (ADR 0012).
const (
	AgentUser = "agent"
	AgentHome = "/home/agent"
	agentPath = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
	// DefaultTerm is used when the host has no TERM (e.g. non-interactive runs).
	DefaultTerm = "xterm-256color"
)

// proxyNames are set by layer 2 and can't be set anywhere else.
var proxyNames = []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy", "NO_PROXY", "no_proxy"}

// identityNames are fixed by layer 1 and can't be overridden.
var identityNames = []string{"HOME", "USER", "LOGNAME", "SHELL"}

var (
	nameRE        = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	secretLikeRE  = regexp.MustCompile(`(?i)_(KEY|TOKEN|SECRET|PASSWORD|CREDENTIALS)$`)
	errReserved   = errors.New("reserved name")
	errSecretLike = errors.New("looks like a secret")
)

// IsReserved reports whether name is set by sandy itself (identity or proxy)
// and so can't appear in harness or sandbox env.
func IsReserved(name string) bool {
	return slices.Contains(identityNames, name) || slices.Contains(proxyNames, name)
}

// CheckName validates a variable name: POSIX-style, not empty.
func CheckName(name string) error {
	if !nameRE.MatchString(name) {
		return fmt.Errorf("invalid variable name %q: use letters, digits and _, not starting with a digit", name)
	}
	return nil
}

// CheckValue rejects values that can't be passed safely as one variable.
func CheckValue(name, value string) error {
	if strings.ContainsRune(value, 0) {
		return fmt.Errorf("%s: value contains a NUL byte", name)
	}
	return nil
}

// CheckUserVar validates one name/value pair from a harness or sandbox
// `env:` block (layers 3 and 4).
func CheckUserVar(name, value string) error {
	if err := CheckName(name); err != nil {
		return err
	}
	if IsReserved(name) {
		return fmt.Errorf("%s: %w: sandy sets it on every exec", name, errReserved)
	}
	if secretLikeRE.MatchString(name) {
		return fmt.Errorf("%s: %w; list it under secrets, not env", name, errSecretLike)
	}
	return CheckValue(name, value)
}

// CheckSecretName validates a secret's name. Secrets may (and usually do)
// look like secrets, but must still be valid and not reserved.
func CheckSecretName(name string) error {
	if err := CheckName(name); err != nil {
		return err
	}
	if IsReserved(name) {
		return fmt.Errorf("secret %s: %w", name, errReserved)
	}
	return nil
}

// Base returns layer 1. root selects root's identity, for execs that run
// as root (audit stream, setup steps); term is the host's TERM, if any.
func Base(root bool, term string) map[string]string {
	if term == "" {
		term = DefaultTerm
	}
	user, home, shell := AgentUser, AgentHome, "/bin/bash"
	if root {
		user, home = "root", "/root"
	}
	return map[string]string{
		"HOME":    home,
		"USER":    user,
		"LOGNAME": user,
		"SHELL":   shell,
		"PATH":    agentPath,
		"LANG":    "C.UTF-8",
		"TERM":    term,
	}
}

// Proxy returns layer 2 for a proxy listening on hostPort (e.g. 10.88.0.1:3128).
func Proxy(hostPort string) map[string]string {
	url := "http://" + hostPort
	noProxy := "localhost,127.0.0.1,::1"
	return map[string]string{
		"HTTP_PROXY":  url,
		"HTTPS_PROXY": url,
		"http_proxy":  url,
		"https_proxy": url,
		"NO_PROXY":    noProxy,
		"no_proxy":    noProxy,
	}
}

// Spec is everything needed to build the environment for one agent exec.
type Spec struct {
	Term          string            // host TERM; empty means DefaultTerm
	ProxyAddr     string            // host:port of sandy-proxy
	Harness       string            // harness name, for error messages
	HarnessEnv    map[string]string // layer 3
	SandboxEnv    map[string]string // layer 4
	HarnessSecret []string          // secret names required by the harness
	SandboxSecret []string          // extra secret names from the sandbox file
	NoSecrets     bool              // drop layer 5 (sandy shell --no-secrets)
}

// SecretNames returns the secret names this exec needs, sorted, or an error
// if a name is listed twice (ADR 0014: two layers naming one secret is an
// error, not an override).
func (s Spec) SecretNames() ([]string, error) {
	if s.NoSecrets {
		return nil, nil
	}
	seen := map[string]string{}
	add := func(names []string, where string) error {
		for _, n := range names {
			if err := CheckSecretName(n); err != nil {
				return fmt.Errorf("%s: %w", where, err)
			}
			if prev, ok := seen[n]; ok {
				return fmt.Errorf("secret %s is listed in both %s and %s", n, prev, where)
			}
			seen[n] = where
		}
		return nil
	}
	if err := add(s.HarnessSecret, "harness "+s.Harness); err != nil {
		return nil, err
	}
	if err := add(s.SandboxSecret, "sandbox secrets"); err != nil {
		return nil, err
	}
	return slices.Sorted(maps.Keys(seen)), nil
}

// Build merges the five layers for an agent exec. secrets maps each name
// from SecretNames to its value; it must hold exactly those names.
func Build(s Spec, secrets map[string]string) (map[string]string, error) {
	out := Base(false, s.Term)
	if s.ProxyAddr != "" { // empty only for a shell without the config (login profile sets it)
		maps.Copy(out, Proxy(s.ProxyAddr))
	}

	for _, layer := range []struct {
		name string
		vars map[string]string
	}{{"harness " + s.Harness + " env", s.HarnessEnv}, {"sandbox env", s.SandboxEnv}} {
		for _, k := range slices.Sorted(maps.Keys(layer.vars)) {
			if err := CheckUserVar(k, layer.vars[k]); err != nil {
				return nil, fmt.Errorf("%s: %w", layer.name, err)
			}
			out[k] = layer.vars[k]
		}
	}

	want, err := s.SecretNames()
	if err != nil {
		return nil, err
	}
	for _, n := range want {
		v, ok := secrets[n]
		if !ok {
			return nil, fmt.Errorf("secret %s has no value", n)
		}
		if err := CheckValue(n, v); err != nil {
			return nil, err
		}
		if _, clash := out[n]; clash {
			return nil, fmt.Errorf("secret %s clashes with a non-secret variable of the same name", n)
		}
		out[n] = v
	}
	for n := range secrets {
		if !slices.Contains(want, n) {
			return nil, fmt.Errorf("secret %s was resolved but not requested", n)
		}
	}
	return out, nil
}

// Manifest is the record of an exec's environment kept in the teardown
// bundle: non-secret values from layers 3–4 and secret names only.
type Manifest struct {
	Env     map[string]string `json:"env"`
	Secrets []string          `json:"secrets"`
}

// NewManifest records s without any secret values.
func NewManifest(s Spec) (Manifest, error) {
	names, err := s.SecretNames()
	if err != nil {
		return Manifest{}, err
	}
	m := Manifest{Env: map[string]string{}, Secrets: names}
	maps.Copy(m.Env, s.HarnessEnv)
	maps.Copy(m.Env, s.SandboxEnv)
	if m.Secrets == nil {
		m.Secrets = []string{}
	}
	return m, nil
}

// Format renders an environment as sorted KEY=VALUE lines, for golden
// files and debugging. Never use it on an environment holding secrets
// outside tests.
func Format(e map[string]string) string {
	var b strings.Builder
	for _, k := range slices.Sorted(maps.Keys(e)) {
		fmt.Fprintf(&b, "%s=%s\n", k, e[k])
	}
	return b.String()
}
