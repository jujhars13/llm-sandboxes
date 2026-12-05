package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ExpandHome replaces a leading ~ or ~/ in p with home.
func ExpandHome(p, home string) string {
	if p == "~" {
		return home
	}
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		return filepath.Join(home, rest)
	}
	return p
}

// SourcePath returns a mount's absolute host path, with ~ expanded.
func (m Mount) SourcePath(home string) string {
	return filepath.Clean(ExpandHome(m.Source, home))
}

// CheckFS runs the checks that need the host filesystem, for one sandbox
// (the one about to be used): mount sources exist, clone sources are git
// repositories, and neither the config directory nor the sandbox file is
// inside a mount source, where the agent could edit them (ADR 0005).
// Extra protected paths (e.g. sandy's state directory, which holds the
// proxy ACL) get the same containment check. It also checks every image's
// cloud-init file exists.
func (c *Config) CheckFS(s *Sandbox, home string, protect ...string) error {
	var errs []error
	addf := func(format string, a ...any) {
		errs = append(errs, fmt.Errorf(s.label()+": "+format, a...))
	}

	protected := append([]string{c.Dir}, protect...)
	if s.File != "" {
		protected = append(protected, s.File)
	}
	for i := range protected {
		protected[i] = realPath(protected[i])
	}

	for i, m := range s.Mounts {
		src := m.SourcePath(home)
		if !filepath.IsAbs(src) {
			addf("mounts[%d].source %q must be absolute or start with ~/", i, m.Source)
			continue
		}
		fi, err := os.Stat(src)
		if err != nil {
			addf("mounts[%d].source: %v", i, err)
			continue
		}
		if !fi.IsDir() {
			addf("mounts[%d].source %s is not a directory", i, src)
			continue
		}
		if m.Mode == ModeClone {
			if _, err := os.Stat(filepath.Join(src, ".git")); err != nil {
				addf("mounts[%d].source %s: mode clone needs a git repository", i, src)
			}
		}
		resolved := realPath(src)
		if resolved == "/" || resolved == realPath(home) {
			addf("mounts[%d].source %s would share the whole root or home directory", i, src)
		}
		for _, p := range protected {
			if within(p, resolved) {
				addf("mounts[%d].source %s contains sandy's config or state (%s); the agent could change its own sandbox", i, src, p)
			}
		}
	}

	for name := range c.Global.Images {
		if _, err := os.Stat(c.CloudInitPath(name)); err != nil {
			errs = append(errs, fmt.Errorf("config.yaml: images.%s.cloud_init: %w", name, err))
		}
	}
	return errors.Join(errs...)
}

// realPath resolves symlinks as far as possible, so a symlinked mount
// source or config directory can't sneak past the containment check.
func realPath(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		return filepath.Clean(p)
	}
	if r, err := filepath.EvalSymlinks(abs); err == nil {
		return r
	}
	return abs
}
