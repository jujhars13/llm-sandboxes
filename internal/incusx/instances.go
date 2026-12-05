package incusx

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"slices"
	"strings"

	"github.com/lxc/incus/v7/shared/api"
)

// Devices is the Incus device map: device name → config.
type Devices = api.DevicesMap

// Spec describes a VM to create.
type Spec struct {
	Name  string
	Image string // image alias, e.g. "sandy-default"
	// ImageServer and ImageProtocol fetch Image from a remote server
	// (see ParseImageRef); empty means a local alias.
	ImageServer   string
	ImageProtocol string
	Profiles      []string
	Config        map[string]string // limits.*, user.sandy.*, …; KeyManaged is always set
	Devices       Devices
	Ephemeral     bool
}

// Instance is the summary sandy needs for ls, logs and down.
type Instance struct {
	Name    string
	Status  string // Running, Stopped, …
	Managed bool   // created by sandy
	IPv4    string // first global IPv4 on eth0, if running
	Config  map[string]string
}

// Running reports whether the instance is running.
func (i Instance) Running() bool { return i.Status == "Running" }

// Create creates (but doesn't start) a VM from an image alias.
func (c *Client) Create(ctx context.Context, s Spec) error {
	ctx, cancel := withDefault(ctx, CreateTimeout)
	defer cancel()

	cfg := maps.Clone(s.Config)
	if cfg == nil {
		cfg = map[string]string{}
	}
	cfg[KeyManaged] = "true"

	req := api.InstancesPost{
		Name:   s.Name,
		Type:   api.InstanceTypeVM,
		Source: api.InstanceSource{Type: "image", Alias: s.Image, Server: s.ImageServer, Protocol: s.ImageProtocol},
		InstancePut: api.InstancePut{
			Profiles:  s.Profiles,
			Config:    cfg,
			Devices:   s.Devices,
			Ephemeral: s.Ephemeral,
		},
	}
	op, err := c.api.CreateInstance(req)
	return wait(ctx, "create "+s.Name, op, err)
}

// Start starts an instance.
func (c *Client) Start(ctx context.Context, name string) error {
	ctx, cancel := withDefault(ctx, DefaultTimeout)
	defer cancel()
	op, err := c.api.UpdateInstanceState(name, api.InstanceStatePut{Action: "start", Timeout: -1}, "")
	return wait(ctx, "start "+name, op, err)
}

// Stop stops an instance. Without force the guest gets 30s to shut down cleanly.
func (c *Client) Stop(ctx context.Context, name string, force bool) error {
	ctx, cancel := withDefault(ctx, DefaultTimeout)
	defer cancel()
	timeout := 30
	if force {
		timeout = -1
	}
	op, err := c.api.UpdateInstanceState(name, api.InstanceStatePut{Action: "stop", Force: force, Timeout: timeout}, "")
	return wait(ctx, "stop "+name, op, err)
}

// Delete force-stops a running instance, then deletes it.
func (c *Client) Delete(ctx context.Context, name string) error {
	ctx, cancel := withDefault(ctx, DefaultTimeout)
	defer cancel()
	inst, _, err := c.api.GetInstance(name)
	if err != nil {
		return wrap("delete "+name, err)
	}
	if inst.StatusCode != api.Stopped {
		if err := c.Stop(ctx, name, true); err != nil {
			return err
		}
	}
	op, err := c.api.DeleteInstance(name)
	return wait(ctx, "delete "+name, op, err)
}

// RootPool returns the storage pool of the default profile's root disk, so
// a sandbox can override the root device (to set its size) on the same pool.
func (c *Client) RootPool(_ context.Context) (string, error) {
	p, _, err := c.api.GetProfile("default")
	if err != nil {
		return "", wrap("get default profile", err)
	}
	pool := p.Devices["root"]["pool"]
	if pool == "" {
		return "", errors.New("the default profile has no root disk with a pool (run `incus admin init`)")
	}
	return pool, nil
}

// Get returns one instance's raw definition.
func (c *Client) Get(_ context.Context, name string) (*api.Instance, error) {
	inst, _, err := c.api.GetInstance(name)
	if err != nil {
		return nil, wrap("get "+name, err)
	}
	return inst, nil
}

// List returns all VMs, sorted by name. With managedOnly, only sandy's.
func (c *Client) List(_ context.Context, managedOnly bool) ([]Instance, error) {
	full, err := c.api.GetInstancesFull(api.InstanceTypeVM)
	if err != nil {
		return nil, wrap("list instances", err)
	}
	out := make([]Instance, 0, len(full))
	for _, f := range full {
		i := Instance{
			Name:    f.Name,
			Status:  f.Status,
			Managed: f.Config[KeyManaged] == "true",
			Config:  f.Config,
		}
		if managedOnly && !i.Managed {
			continue
		}
		if f.State != nil {
			i.IPv4 = nicIPv4(f.State.Network, f.Config["volatile.eth0.hwaddr"])
		}
		out = append(out, i)
	}
	slices.SortFunc(out, func(a, b Instance) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

// nicIPv4 finds the IPv4 of sandy's NIC. In a VM the guest names the
// interface itself (e.g. enp5s0, not eth0), so match on the MAC Incus gave
// the eth0 device. Without a MAC, fall back to the first global IPv4.
func nicIPv4(nets map[string]api.InstanceStateNetwork, hwaddr string) string {
	if hwaddr != "" {
		for _, n := range nets {
			if strings.EqualFold(n.Hwaddr, hwaddr) {
				return firstIPv4(n)
			}
		}
		return ""
	}
	names := slices.Sorted(maps.Keys(nets))
	for _, name := range names {
		if ip := firstIPv4(nets[name]); ip != "" {
			return ip
		}
	}
	return ""
}

func firstIPv4(n api.InstanceStateNetwork) string {
	for _, a := range n.Addresses {
		if a.Family != "inet" || a.Scope != "global" {
			continue
		}
		if ip, err := netip.ParseAddr(a.Address); err == nil && ip.Is4() {
			return ip.String()
		}
	}
	return ""
}

// update applies fn to the instance's writable definition and saves it,
// using the ETag so a concurrent change fails instead of being overwritten.
func (c *Client) update(ctx context.Context, name, what string, fn func(*api.InstancePut) error) error {
	ctx, cancel := withDefault(ctx, DefaultTimeout)
	defer cancel()
	inst, etag, err := c.api.GetInstance(name)
	if err != nil {
		return wrap(what+" "+name, err)
	}
	put := inst.Writable()
	if put.Config == nil {
		put.Config = map[string]string{}
	}
	if put.Devices == nil {
		put.Devices = map[string]map[string]string{}
	}
	if err := fn(&put); err != nil {
		return fmt.Errorf("%s %s: %w", what, name, err)
	}
	op, err := c.api.UpdateInstance(name, put, etag)
	return wait(ctx, what+" "+name, op, err)
}

// SetConfig sets instance config keys. An empty value removes the key.
func (c *Client) SetConfig(ctx context.Context, name string, kv map[string]string) error {
	return c.update(ctx, name, "set config on", func(p *api.InstancePut) error {
		for k, v := range kv {
			if v == "" {
				delete(p.Config, k)
			} else {
				p.Config[k] = v
			}
		}
		return nil
	})
}

// UpdateDevices lets fn edit the instance's own (non-profile) devices, then
// applies the result. On a running VM, Incus hot-plugs the difference (M0:
// virtiofs add, remove and readonly toggles all work live).
func (c *Client) UpdateDevices(ctx context.Context, name string, fn func(Devices) error) error {
	return c.update(ctx, name, "update devices on", func(p *api.InstancePut) error {
		return fn(p.Devices)
	})
}
