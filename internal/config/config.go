// Package config loads and validates sandy's YAML configuration (ADR 0005):
// a global config.yaml plus one file per sandbox under sandboxes/.
//
// Loading is strict (unknown keys are errors). Validate checks the files
// against each other without touching the filesystem; CheckFS adds the
// checks that need it (mount sources exist, no config inside a mount).
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// File and directory names inside the config directory.
const (
	GlobalFile   = "config.yaml"
	SandboxesDir = "sandboxes"
)

// Global is ~/.config/sandy/config.yaml.
type Global struct {
	Network      Network                 `yaml:"network"`
	Images       map[string]Image        `yaml:"images"`
	DefaultImage string                  `yaml:"default_image"`
	ImagesMaxAge Duration                `yaml:"images_max_age"`
	ImagesKeep   int                     `yaml:"images_keep"`
	Allowlist    []string                `yaml:"allowlist"`
	Sizes        map[string]Size         `yaml:"sizes"`
	Harnesses    map[string]Harness      `yaml:"harnesses"`
	Secrets      map[string]SecretSource `yaml:"secrets"`
}

// Network is the sandbox bridge and the proxy on it.
type Network struct {
	Bridge  string   `yaml:"bridge"`
	CIDR    Prefix   `yaml:"cidr"`
	Proxy   AddrPort `yaml:"proxy"`
	BuildIP Addr     `yaml:"build_ip"`
}

// Image is one layer: either Base (a remote image) or From (another image
// in this config), plus the cloud-init file applied on top.
type Image struct {
	Base      string `yaml:"base"`
	From      string `yaml:"from"`
	CloudInit string `yaml:"cloud_init"` // relative to the config directory
}

// Size is a VM's resources.
type Size struct {
	CPU    int      `yaml:"cpu"`
	Memory ByteSize `yaml:"memory"`
	Disk   ByteSize `yaml:"disk"`
}

// Harness is a command `sandy run` can start.
type Harness struct {
	Cmd     []string          `yaml:"cmd"`
	Secrets []string          `yaml:"secrets"`
	Env     map[string]string `yaml:"env"`
}

// SecretSource says where a secret's value comes from: exactly one field is set.
type SecretSource struct {
	Keyring string `yaml:"keyring"`
	File    string `yaml:"file"`
}

// Sandbox is ~/.config/sandy/sandboxes/<name>.yaml.
type Sandbox struct {
	Name              string            `yaml:"name"`
	Image             string            `yaml:"image"`
	Size              SizeRef           `yaml:"size"`
	IP                Addr              `yaml:"ip"`
	Harness           string            `yaml:"harness"`
	Mounts            []Mount           `yaml:"mounts"`
	AllowlistExtra    []string          `yaml:"allowlist_extra"`
	Env               map[string]string `yaml:"env"`
	Secrets           []string          `yaml:"secrets"`
	SnapshotBeforeRun bool              `yaml:"snapshot_before_run"`
	Ephemeral         bool              `yaml:"ephemeral"`

	// File is the path the sandbox was loaded from.
	File string `yaml:"-"`
}

// Mount modes (ADR 0009).
const (
	ModeClone = "clone"
	ModeRW    = "rw"
	ModeRO    = "ro"
)

// Mount shares a host directory into the VM.
type Mount struct {
	Source string `yaml:"source"`
	Path   string `yaml:"path"`
	Mode   string `yaml:"mode"`
}

// Config is a whole config directory.
type Config struct {
	Dir       string
	Global    *Global
	Sandboxes map[string]*Sandbox
}

// DefaultDir is $XDG_CONFIG_HOME/sandy, or ~/.config/sandy.
func DefaultDir() (string, error) {
	if d := os.Getenv("XDG_CONFIG_HOME"); d != "" {
		return filepath.Join(d, "sandy"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "sandy"), nil
}

// decodeStrict decodes exactly one YAML document into v, rejecting unknown keys.
func decodeStrict(data []byte, v any) error {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(v); err != nil {
		if errors.Is(err, io.EOF) {
			return errors.New("file is empty")
		}
		return err
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return errors.New("only one YAML document is allowed")
	}
	return nil
}

// ParseGlobal decodes a global config.
func ParseGlobal(data []byte) (*Global, error) {
	var g Global
	if err := decodeStrict(data, &g); err != nil {
		return nil, err
	}
	if g.ImagesKeep == 0 {
		g.ImagesKeep = 3
	}
	return &g, nil
}

// ParseSandbox decodes a sandbox file.
func ParseSandbox(data []byte) (*Sandbox, error) {
	var s Sandbox
	if err := decodeStrict(data, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

// Load reads and validates a config directory. Warnings are problems that
// don't stop sandy from working (e.g. settings accepted but not enforced yet).
func Load(dir string) (*Config, []string, error) {
	gpath := filepath.Join(dir, GlobalFile)
	data, err := os.ReadFile(gpath) //nolint:gosec // path is sandy's own config dir
	if err != nil {
		return nil, nil, err
	}
	g, err := ParseGlobal(data)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w", gpath, err)
	}
	c := &Config{Dir: dir, Global: g, Sandboxes: map[string]*Sandbox{}}

	files, err := filepath.Glob(filepath.Join(dir, SandboxesDir, "*.yaml"))
	if err != nil {
		return nil, nil, err
	}
	var errs []error
	for _, f := range files {
		data, err := os.ReadFile(f) //nolint:gosec // path is sandy's own config dir
		if err != nil {
			errs = append(errs, err)
			continue
		}
		s, err := ParseSandbox(data)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", f, err))
			continue
		}
		s.File = f
		c.Sandboxes[strings.TrimSuffix(filepath.Base(f), ".yaml")] = s
	}
	if err := errors.Join(errs...); err != nil {
		return nil, nil, err
	}
	warnings, err := c.Validate()
	if err != nil {
		return nil, warnings, err
	}
	return c, warnings, nil
}

// Sandbox returns the named sandbox.
func (c *Config) Sandbox(name string) (*Sandbox, error) {
	s, ok := c.Sandboxes[name]
	if !ok {
		return nil, fmt.Errorf("no sandbox %q (expected %s)", name,
			filepath.Join(c.Dir, SandboxesDir, name+".yaml"))
	}
	return s, nil
}

// SandboxNames returns all sandbox names, sorted.
func (c *Config) SandboxNames() []string {
	return slices.Sorted(maps.Keys(c.Sandboxes))
}

// ImageFor returns the image a sandbox uses (its own, or default_image).
func (c *Config) ImageFor(s *Sandbox) string {
	if s.Image != "" {
		return s.Image
	}
	return c.Global.DefaultImage
}

// SizeFor resolves a sandbox's size reference.
func (c *Config) SizeFor(s *Sandbox) (Size, error) {
	if s.Size.Inline != nil {
		return *s.Size.Inline, nil
	}
	sz, ok := c.Global.Sizes[s.Size.Name]
	if !ok {
		return Size{}, fmt.Errorf("unknown size %q", s.Size.Name)
	}
	return sz, nil
}

// CloudInitPath returns the absolute path of an image's cloud-init file.
func (c *Config) CloudInitPath(image string) string {
	p := c.Global.Images[image].CloudInit
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(c.Dir, p)
}
