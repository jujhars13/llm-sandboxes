package config

import (
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// ByteSize is a size such as 8GiB. Raw keeps the text, which Incus accepts
// as-is for limits.memory and the root disk size.
type ByteSize struct {
	Bytes uint64
	Raw   string
}

var sizeRE = regexp.MustCompile(`^([0-9]+)(B|KiB|MiB|GiB|TiB|kB|MB|GB|TB)$`)

var sizeUnits = map[string]uint64{
	"B": 1, "KiB": 1 << 10, "MiB": 1 << 20, "GiB": 1 << 30, "TiB": 1 << 40,
	"kB": 1e3, "MB": 1e6, "GB": 1e9, "TB": 1e12,
}

// ParseByteSize parses e.g. "8GiB" or "500MB".
func ParseByteSize(s string) (ByteSize, error) {
	m := sizeRE.FindStringSubmatch(s)
	if m == nil {
		return ByteSize{}, fmt.Errorf("invalid size %q: want a whole number and a unit, e.g. 8GiB", s)
	}
	n, err := strconv.ParseUint(m[1], 10, 64)
	if err != nil {
		return ByteSize{}, fmt.Errorf("invalid size %q: %w", s, err)
	}
	unit := sizeUnits[m[2]]
	if n > ^uint64(0)/unit {
		return ByteSize{}, fmt.Errorf("invalid size %q: too large", s)
	}
	return ByteSize{Bytes: n * unit, Raw: s}, nil
}

// UnmarshalYAML implements yaml.Unmarshaler.
func (b *ByteSize) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind != yaml.ScalarNode {
		return fmt.Errorf("line %d: size must be a string such as 8GiB", n.Line)
	}
	v, err := ParseByteSize(n.Value)
	if err != nil {
		return fmt.Errorf("line %d: %w", n.Line, err)
	}
	*b = v
	return nil
}

// Duration is a time.Duration that also accepts whole days ("7d").
type Duration struct{ time.Duration }

// ParseDuration parses Go durations plus a "<n>d" form.
func ParseDuration(s string) (time.Duration, error) {
	if d, ok := strings.CutSuffix(s, "d"); ok {
		n, err := strconv.Atoi(d)
		if err != nil || n < 0 {
			return 0, fmt.Errorf("invalid duration %q", s)
		}
		return time.Duration(n) * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("invalid duration %q: use e.g. 7d or 12h", s)
	}
	return d, nil
}

// UnmarshalYAML implements yaml.Unmarshaler.
func (d *Duration) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind != yaml.ScalarNode {
		return fmt.Errorf("line %d: duration must be a string such as 7d", n.Line)
	}
	v, err := ParseDuration(n.Value)
	if err != nil {
		return fmt.Errorf("line %d: %w", n.Line, err)
	}
	d.Duration = v
	return nil
}

// SizeRef is a sandbox's size: the name of a global size, or an inline Size.
type SizeRef struct {
	Name   string
	Inline *Size
}

// UnmarshalYAML implements yaml.Unmarshaler. Node.Decode doesn't inherit
// the decoder's KnownFields, so inline keys are checked here.
func (r *SizeRef) UnmarshalYAML(n *yaml.Node) error {
	switch n.Kind {
	case yaml.ScalarNode:
		*r = SizeRef{Name: n.Value}
		return nil
	case yaml.MappingNode:
		if err := checkKeys(n, "cpu", "memory", "disk"); err != nil {
			return err
		}
		var s Size
		if err := n.Decode(&s); err != nil {
			return err
		}
		*r = SizeRef{Inline: &s}
		return nil
	default:
		return fmt.Errorf("line %d: size must be a name or {cpu, memory, disk}", n.Line)
	}
}

func checkKeys(n *yaml.Node, allowed ...string) error {
	for i := 0; i+1 < len(n.Content); i += 2 {
		k := n.Content[i]
		if !slices.Contains(allowed, k.Value) {
			return fmt.Errorf("line %d: field %s not found (allowed: %s)", k.Line, k.Value, strings.Join(allowed, ", "))
		}
	}
	return nil
}

// The netip wrappers below exist so YAML errors carry a line number and
// say what was expected.

// Addr is an IP address in YAML.
type Addr struct{ netip.Addr }

// Prefix is a CIDR in YAML.
type Prefix struct{ netip.Prefix }

// AddrPort is an ip:port in YAML.
type AddrPort struct{ netip.AddrPort }

func scalar(n *yaml.Node, what string) (string, error) {
	if n.Kind != yaml.ScalarNode {
		return "", fmt.Errorf("line %d: want %s", n.Line, what)
	}
	return n.Value, nil
}

// UnmarshalYAML implements yaml.Unmarshaler.
func (a *Addr) UnmarshalYAML(n *yaml.Node) error {
	v, err := scalar(n, "an IPv4 address")
	if err != nil {
		return err
	}
	if a.Addr, err = netip.ParseAddr(v); err != nil {
		return fmt.Errorf("line %d: %q is not an IP address", n.Line, v)
	}
	return nil
}

// UnmarshalYAML implements yaml.Unmarshaler.
func (p *Prefix) UnmarshalYAML(n *yaml.Node) error {
	v, err := scalar(n, "a CIDR such as 10.88.0.0/24")
	if err != nil {
		return err
	}
	if p.Prefix, err = netip.ParsePrefix(v); err != nil {
		return fmt.Errorf("line %d: %q is not a CIDR such as 10.88.0.0/24", n.Line, v)
	}
	return nil
}

// UnmarshalYAML implements yaml.Unmarshaler.
func (a *AddrPort) UnmarshalYAML(n *yaml.Node) error {
	v, err := scalar(n, "an ip:port such as 10.88.0.1:3128")
	if err != nil {
		return err
	}
	if a.AddrPort, err = netip.ParseAddrPort(v); err != nil {
		return fmt.Errorf("line %d: %q is not an ip:port such as 10.88.0.1:3128", n.Line, v)
	}
	return nil
}
