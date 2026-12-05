package config

import (
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/jujhars13/llm-sandboxes/internal/env"
)

var (
	// Incus instance names: we keep to a safe subset (lowercase, DNS-label style).
	nameRE = regexp.MustCompile(`^[a-z][a-z0-9-]{0,61}[a-z0-9]$|^[a-z]$`)
	// Allowlist entries: a hostname, optionally with a leading "*.".
	hostRE = regexp.MustCompile(`^(\*\.)?([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]{0,61}[a-z0-9]$`)
	// Linux interface names (it is rendered into the nft table).
	ifnameRE = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,14}$`)
)

// Guest paths a mount may not cover: mounting over them would break or
// subvert the VM. /home/agent itself is out too (it would hide the agent's
// home); subdirectories are fine.
var forbiddenMountRoots = []string{
	"/bin", "/boot", "/dev", "/etc", "/lib", "/lib32", "/lib64", "/proc", "/root",
	"/run", "/sbin", "/sys", "/usr", "/var",
}

// errorList collects validation errors with a common prefix.
type errorList struct {
	prefix string
	errs   []error
}

func (l *errorList) addf(format string, a ...any) {
	l.errs = append(l.errs, fmt.Errorf(l.prefix+format, a...))
}

func (l *errorList) err() error { return errors.Join(l.errs...) }

// Validate checks the global config on its own.
func (g *Global) Validate() error {
	l := &errorList{prefix: "config.yaml: "}
	n := g.Network

	switch {
	case n.Bridge == "":
		l.addf("network.bridge is required")
	case !ifnameRE.MatchString(n.Bridge):
		l.addf("network.bridge %q is not a valid interface name (up to 15 of a-z A-Z 0-9 _ . -)", n.Bridge)
	}
	switch {
	case !n.CIDR.IsValid():
		l.addf("network.cidr is required")
	case !n.CIDR.Addr().Is4():
		l.addf("network.cidr must be IPv4")
	case n.CIDR.Prefix != n.CIDR.Masked():
		l.addf("network.cidr %s has host bits set (did you mean %s?)", n.CIDR, n.CIDR.Masked())
	case n.CIDR.Bits() > 29:
		l.addf("network.cidr %s is too small", n.CIDR)
	default:
		if !n.Proxy.IsValid() || n.Proxy.Port() == 0 {
			l.addf("network.proxy must be ip:port")
		} else if !usableHost(n.CIDR.Prefix, n.Proxy.Addr()) {
			l.addf("network.proxy %s is not a host address in %s", n.Proxy.Addr(), n.CIDR)
		}
		if n.BuildIP.IsValid() {
			if !usableHost(n.CIDR.Prefix, n.BuildIP.Addr) {
				l.addf("network.build_ip %s is not a host address in %s", n.BuildIP, n.CIDR)
			} else if n.BuildIP.Addr == n.Proxy.Addr() {
				l.addf("network.build_ip must differ from the proxy address")
			}
		}
	}

	g.validateImages(l)

	if g.ImagesKeep < 1 {
		l.addf("images_keep must be at least 1")
	}
	if g.ImagesMaxAge.Duration < 0 {
		l.addf("images_max_age must not be negative")
	}

	if len(g.Allowlist) == 0 {
		l.addf("allowlist is empty: sandboxes could not reach any harness API")
	}
	for _, h := range g.Allowlist {
		if !hostRE.MatchString(h) {
			l.addf("allowlist: %q is not a lowercase hostname or *.domain", h)
		}
	}

	for _, name := range slices.Sorted(maps.Keys(g.Sizes)) {
		if err := g.Sizes[name].validate(); err != nil {
			l.addf("sizes.%s: %v", name, err)
		}
	}

	for _, name := range slices.Sorted(maps.Keys(g.Secrets)) {
		src := g.Secrets[name]
		if err := env.CheckSecretName(name); err != nil {
			l.addf("secrets: %v", err)
		}
		if (src.Keyring == "") == (src.File == "") {
			l.addf("secrets.%s: set exactly one of keyring or file", name)
		}
	}

	if len(g.Harnesses) == 0 {
		l.addf("harnesses: at least one is required")
	}
	for _, name := range slices.Sorted(maps.Keys(g.Harnesses)) {
		h := g.Harnesses[name]
		if !nameRE.MatchString(name) {
			l.addf("harnesses: %q is not a valid name (lowercase letters, digits, -)", name)
		}
		if len(h.Cmd) == 0 || h.Cmd[0] == "" {
			l.addf("harnesses.%s.cmd is required", name)
		}
		for _, k := range slices.Sorted(maps.Keys(h.Env)) {
			if err := env.CheckUserVar(k, h.Env[k]); err != nil {
				l.addf("harnesses.%s.env: %v", name, err)
			}
		}
		seen := map[string]bool{}
		for _, s := range h.Secrets {
			if seen[s] {
				l.addf("harnesses.%s.secrets: %s is listed twice", name, s)
			}
			seen[s] = true
			if _, ok := g.Secrets[s]; !ok {
				l.addf("harnesses.%s.secrets: %s is not defined under secrets:", name, s)
			}
		}
	}
	return l.err()
}

func (g *Global) validateImages(l *errorList) {
	if len(g.Images) == 0 {
		l.addf("images: at least one is required")
		return
	}
	for _, name := range slices.Sorted(maps.Keys(g.Images)) {
		img := g.Images[name]
		if !nameRE.MatchString(name) {
			l.addf("images: %q is not a valid name (lowercase letters, digits, -)", name)
		}
		if (img.Base == "") == (img.From == "") {
			l.addf("images.%s: set exactly one of base or from", name)
		}
		if img.From != "" {
			if _, ok := g.Images[img.From]; !ok {
				l.addf("images.%s.from: unknown image %q", name, img.From)
			}
		}
		if img.CloudInit == "" {
			l.addf("images.%s.cloud_init is required", name)
		}
	}
	// Cycles: follow `from` until a base image, at most len(images) steps.
	for _, name := range slices.Sorted(maps.Keys(g.Images)) {
		cur, steps := name, 0
		for g.Images[cur].From != "" && steps <= len(g.Images) {
			cur = g.Images[cur].From
			steps++
		}
		if steps > len(g.Images) {
			l.addf("images.%s: from chain has a cycle", name)
		}
	}
	if g.DefaultImage == "" {
		l.addf("default_image is required")
	} else if _, ok := g.Images[g.DefaultImage]; !ok {
		l.addf("default_image: unknown image %q", g.DefaultImage)
	}
}

func (s Size) validate() error {
	var errs []error
	if s.CPU < 1 {
		errs = append(errs, errors.New("cpu must be at least 1"))
	}
	if s.Memory.Bytes < 512<<20 {
		errs = append(errs, errors.New("memory must be at least 512MiB"))
	}
	if s.Disk.Bytes < 5<<30 {
		errs = append(errs, errors.New("disk must be at least 5GiB"))
	}
	return errors.Join(errs...)
}

// usableHost reports whether ip is a host address in p (not the network or
// broadcast address).
func usableHost(p netip.Prefix, ip netip.Addr) bool {
	if !ip.Is4() || !p.Contains(ip) || ip == p.Addr() {
		return false
	}
	b := p.Addr().As4()
	hostBits := 32 - p.Bits()
	for i := range 4 {
		bits := min(max(hostBits-8*(3-i), 0), 8)
		b[i] |= byte(1<<bits - 1)
	}
	return ip != netip.AddrFrom4(b)
}

// Validate checks a sandbox against the global config. It doesn't check
// other sandboxes (see Config.Validate) or the filesystem (see CheckFS).
func (s *Sandbox) Validate(g *Global) (warnings []string, err error) {
	l := &errorList{prefix: s.label() + ": "}

	if !nameRE.MatchString(s.Name) {
		l.addf("name %q must be lowercase letters, digits and -, starting with a letter", s.Name)
	}

	if s.Image != "" {
		if _, ok := g.Images[s.Image]; !ok {
			l.addf("image: unknown image %q", s.Image)
		}
	}

	switch {
	case s.Size.Inline != nil:
		if err := s.Size.Inline.validate(); err != nil {
			l.addf("size: %v", err)
		}
	case s.Size.Name == "":
		l.addf("size is required (a name from sizes: or {cpu, memory, disk})")
	default:
		if _, ok := g.Sizes[s.Size.Name]; !ok {
			l.addf("size: unknown size %q", s.Size.Name)
		}
	}

	n := g.Network
	switch {
	case !s.IP.IsValid():
		l.addf("ip is required")
	case n.CIDR.IsValid() && !usableHost(n.CIDR.Prefix, s.IP.Addr):
		l.addf("ip %s is not a host address in %s", s.IP, n.CIDR)
	case s.IP.Addr == n.Proxy.Addr():
		l.addf("ip %s is the proxy address", s.IP)
	case n.BuildIP.IsValid() && s.IP == n.BuildIP:
		l.addf("ip %s is reserved for image builds", s.IP)
	}

	var harnessSecrets []string
	if s.Harness == "" {
		l.addf("harness is required")
	} else if h, ok := g.Harnesses[s.Harness]; !ok {
		l.addf("harness: unknown harness %q", s.Harness)
	} else {
		harnessSecrets = h.Secrets
	}

	s.validateMounts(l)

	for _, k := range slices.Sorted(maps.Keys(s.Env)) {
		if err := env.CheckUserVar(k, s.Env[k]); err != nil {
			l.addf("env: %v", err)
		}
	}
	for _, name := range s.Secrets {
		if _, ok := g.Secrets[name]; !ok {
			l.addf("secrets: %s is not defined in config.yaml secrets:", name)
		}
	}
	spec := env.Spec{Harness: s.Harness, HarnessSecret: harnessSecrets, SandboxSecret: s.Secrets}
	if _, err := spec.SecretNames(); err != nil {
		l.addf("secrets: %v", err)
	}

	for _, h := range s.AllowlistExtra {
		if !hostRE.MatchString(h) {
			l.addf("allowlist_extra: %q is not a lowercase hostname or *.domain", h)
		}
	}
	if len(s.AllowlistExtra) > 0 {
		warnings = append(warnings, s.label()+": allowlist_extra has no effect until per-VM proxy ACLs exist (M4)")
	}
	if s.SnapshotBeforeRun {
		warnings = append(warnings, s.label()+": snapshot_before_run is not implemented yet (M3) and is ignored")
	}
	if s.Ephemeral {
		warnings = append(warnings, s.label()+": ephemeral is not implemented yet (M3) and is ignored")
	}
	return warnings, l.err()
}

func (s *Sandbox) validateMounts(l *errorList) {
	var paths []string
	for i, m := range s.Mounts {
		where := fmt.Sprintf("mounts[%d]", i)
		if m.Source == "" {
			l.addf("%s.source is required", where)
		}
		switch m.Mode {
		case ModeClone, ModeRW, ModeRO:
		case "":
			l.addf("%s.mode is required (clone, rw or ro)", where)
		default:
			l.addf("%s.mode %q must be clone, rw or ro", where, m.Mode)
		}
		p := m.Path
		if !path.IsAbs(p) || path.Clean(p) != p || p == "/" {
			l.addf("%s.path %q must be a clean absolute path other than /", where, p)
			continue
		}
		if p == "/home/agent" || p == "/home" {
			l.addf("%s.path %s would hide the agent's home; use a subdirectory or /work", where, p)
		}
		for _, root := range forbiddenMountRoots {
			if within(p, root) {
				l.addf("%s.path %s is inside system directory %s", where, p, root)
			}
		}
		for _, other := range paths {
			if within(p, other) || within(other, p) {
				l.addf("%s.path %s overlaps another mount at %s", where, p, other)
			}
		}
		paths = append(paths, p)
	}
}

// within reports whether p is dir or inside it (slash-separated paths).
func within(p, dir string) bool {
	return p == dir || strings.HasPrefix(p, strings.TrimSuffix(dir, "/")+"/")
}

func (s *Sandbox) label() string {
	if s.File != "" {
		return path.Join(SandboxesDir, path.Base(s.File))
	}
	return "sandbox " + s.Name
}

// Validate checks the whole config: the global file, every sandbox, and
// rules across sandboxes (unique IPs, names matching file names).
func (c *Config) Validate() (warnings []string, err error) {
	var errs []error
	if err := c.Global.Validate(); err != nil {
		errs = append(errs, err)
	}
	ips := map[Addr]string{}
	for _, key := range c.SandboxNames() {
		s := c.Sandboxes[key]
		if s.Name != key {
			errs = append(errs, fmt.Errorf("%s: name %q must match the file name (%s.yaml)", s.label(), s.Name, key))
		}
		w, err := s.Validate(c.Global)
		warnings = append(warnings, w...)
		if err != nil {
			errs = append(errs, err)
		}
		if s.IP.IsValid() {
			if other, dup := ips[s.IP]; dup {
				errs = append(errs, fmt.Errorf("%s: ip %s is also used by %s", s.label(), s.IP, other))
			}
			ips[s.IP] = key
		}
	}
	return warnings, errors.Join(errs...)
}
