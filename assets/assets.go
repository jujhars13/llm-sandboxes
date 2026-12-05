// Package assets holds the files sandy renders from config.yaml and writes
// to the host: the proxy's compose project and smokescreen config (ADR 0006,
// ADR 0007), and the nft table and its systemd unit (ADR 0003).
package assets

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"text/template"

	"github.com/jujhars13/llm-sandboxes/internal/config"
)

// Names everything on the host shares (README → Naming).
const (
	ComposeProject = "sandy"
	ProxyContainer = "sandy-proxy"
	// ProxyUID runs the proxy; the nft output chain matches it.
	ProxyUID = 64128
	// SmokescreenImage is pinned by digest (M0).
	SmokescreenImage = "ghcr.io/stripe/smokescreen:v1.0.1@sha256:e62052a184ce5ef97c32b00a32583fc5376d4ca5d9ec941cf9a4566eef0556e8"
)

// Rendered file names.
const (
	ComposeFile     = "compose.yaml"
	SmokescreenFile = "smokescreen.yaml"
	ACLFile         = "acl.yaml"
	NFTFile         = "sandy.nft"
	NFTUnitFile     = "sandy-nft.service"
)

// Ranges the proxy must never reach. Both layers use them: smokescreen's
// deny_ranges and the nft output chain for the proxy uid.
var (
	denyV4 = []string{
		"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8",
		"169.254.0.0/16", "172.16.0.0/12", "192.168.0.0/16", "224.0.0.0/4",
	}
	denyV6 = []string{"::1/128", "fc00::/7", "fe80::/10", "ff00::/8"}
)

//go:embed proxy/*.tmpl host/*
var files embed.FS

var funcs = template.FuncMap{
	// q quotes a string for YAML (a JSON string is a valid YAML scalar).
	"q": func(s string) (string, error) {
		b, err := json.Marshal(s)
		return string(b), err
	},
	"path": filepath.Join,
	"join": strings.Join,
}

type data struct {
	Project, Container, Image string
	UID                       int
	Dir                       string
	Bridge, ProxyIP           string
	ProxyPort                 uint16
	Allowlist                 []string
	DenyRanges                []string
	DenyV4, DenyV6            []string
}

func newData(g *config.Global, dir string) (data, error) {
	if err := g.Validate(); err != nil {
		return data{}, err
	}
	d := data{
		Project:   ComposeProject,
		Container: ProxyContainer,
		Image:     SmokescreenImage,
		UID:       ProxyUID,
		Dir:       dir,
		Bridge:    g.Network.Bridge,
		ProxyIP:   g.Network.Proxy.Addr().String(),
		ProxyPort: g.Network.Proxy.Port(),
		Allowlist: g.Allowlist,
		DenyV4:    denyV4,
		DenyV6:    denyV6,
	}
	// The sandbox subnet is denied too, even if it isn't in a private range,
	// so the proxy can't be used to reach other sandboxes.
	d.DenyRanges = append(append([]string{g.Network.CIDR.String()}, denyV4...), denyV6...)
	return d, nil
}

func render(name string, d data) ([]byte, error) {
	t, err := template.New(filepath.Base(name)).Funcs(funcs).Option("missingkey=error").ParseFS(files, name)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	if err := t.Execute(&b, d); err != nil {
		return nil, fmt.Errorf("render %s: %w", name, err)
	}
	return b.Bytes(), nil
}

// Proxy renders the proxy's compose project. dir is the absolute host
// directory the files will be written to (compose bind-mounts from it).
// Keys are file names in dir.
func Proxy(g *config.Global, dir string) (map[string][]byte, error) {
	if !filepath.IsAbs(dir) {
		return nil, fmt.Errorf("proxy dir %q must be absolute", dir)
	}
	d, err := newData(g, dir)
	if err != nil {
		return nil, err
	}
	out := map[string][]byte{}
	for name, tmpl := range map[string]string{
		ComposeFile:     "proxy/compose.yaml.tmpl",
		SmokescreenFile: "proxy/smokescreen.yaml.tmpl",
		ACLFile:         "proxy/acl.yaml.tmpl",
	} {
		if out[name], err = render(tmpl, d); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Host renders the root-owned files `sandy setup` installs: the nft table
// (for /etc/sandy) and its systemd unit.
func Host(g *config.Global) (map[string][]byte, error) {
	d, err := newData(g, "")
	if err != nil {
		return nil, err
	}
	nft, err := render("host/sandy.nft.tmpl", d)
	if err != nil {
		return nil, err
	}
	unit, err := files.ReadFile("host/" + NFTUnitFile)
	if err != nil {
		return nil, err
	}
	return map[string][]byte{NFTFile: nft, NFTUnitFile: unit}, nil
}
