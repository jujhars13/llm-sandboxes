package main

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/alecthomas/kong"

	"github.com/jujhars13/llm-sandboxes/assets"
)

// ProxyCmd manages sandy-proxy. `up` starts it too, so these are for
// applying allowlist changes and checking on it.
type ProxyCmd struct {
	Up      ProxyUpCmd      `cmd:"" help:"Render the config and start the proxy, or restart it if the config changed."`
	Status  ProxyStatusCmd  `cmd:"" help:"Show the proxy container's state."`
	Restart ProxyRestartCmd `cmd:"" help:"Re-render the config and restart the proxy (drops open connections)."`
}

// ProxyUpCmd implements proxy up.
type ProxyUpCmd struct{}

// Run implements proxy up.
func (ProxyUpCmd) Run(g *Globals, k *kong.Context) error {
	h, err := g.load(k.Stderr, configRequired)
	if err != nil {
		return err
	}
	return h.proxy(k.Stderr).Up(context.Background())
}

// ProxyStatusCmd implements proxy status.
type ProxyStatusCmd struct{}

// Run implements proxy status.
func (ProxyStatusCmd) Run(g *Globals, k *kong.Context) error {
	h, err := g.load(k.Stderr, configRequired)
	if err != nil {
		return err
	}
	p := h.proxy(k.Stderr)
	st, err := p.Status(context.Background())
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(k.Stdout, "%s: %s (listen %s, config in %s)\n", assets.ProxyContainer, st, h.cfg.Global.Network.Proxy, p.Dir)
	return err
}

// ProxyRestartCmd implements proxy restart.
type ProxyRestartCmd struct{}

// Run implements proxy restart.
func (ProxyRestartCmd) Run(g *Globals, k *kong.Context) error {
	h, err := g.load(k.Stderr, configRequired)
	if err != nil {
		return err
	}
	return h.proxy(k.Stderr).Restart(context.Background())
}

// SetupCmd renders the root-owned host files and prints how to install
// them. Doing the root steps itself is M2.
type SetupCmd struct{}

// Run implements setup.
func (SetupCmd) Run(g *Globals, k *kong.Context) error {
	h, err := g.load(k.Stderr, configRequired)
	if err != nil {
		return err
	}
	files, err := assets.Host(h.cfg.Global)
	if err != nil {
		return err
	}
	dir := filepath.Join(h.stateDir, "host")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		if err := os.WriteFile(filepath.Join(dir, name), files[name], 0o644); err != nil { //nolint:gosec // root installs these; not secret
			return err
		}
	}
	nft, unit := filepath.Join(dir, assets.NFTFile), filepath.Join(dir, assets.NFTUnitFile)
	_, err = fmt.Fprintf(k.Stdout, `Wrote %s and %s.
Review them, then install as root (rerun after changing network: in config.yaml):

  sudo nft -c -f %s
  sudo install -D -m 0644 %s /etc/sandy/sandy.nft
  sudo install -m 0644 %s /etc/systemd/system/sandy-nft.service
  sudo systemctl daemon-reload
  sudo systemctl enable sandy-nft incus.service
  sudo systemctl restart sandy-nft
  sudo nft list table inet sandy
`, nft, unit, nft, nft, unit)
	return err
}
