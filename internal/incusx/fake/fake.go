// Package fake is an in-memory stand-in for the Incus API (incusx.API), so
// command logic can be tested without KVM. It models instances, their state,
// ETags, files and exec; it doesn't model images, profiles or networking.
package fake

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"maps"
	"net/http"
	"strconv"
	"sync"

	"github.com/gorilla/websocket"
	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"
)

// ExecFunc handles one exec. It may write to args.Stdout/Stderr and returns
// the exit code. The fake closes args.DataDone afterwards.
type ExecFunc func(instance string, req api.InstanceExecPost, args *incus.InstanceExecArgs) int

// Server is a fake Incus server. The zero value is not usable; call New.
type Server struct {
	mu        sync.Mutex
	instances map[string]*api.InstanceFull
	etags     map[string]int
	files     map[string][]byte // "instance:/path"

	// Exec handles exec calls. Default: exit 0, no output.
	Exec ExecFunc
	// Err, if set for a method name (e.g. "CreateInstance"), is returned by it.
	Err map[string]error
	// Calls records method names in call order.
	Calls []string
	// RootPool is the default profile's root disk pool ("" = no root disk).
	RootPool string
}

// New returns an empty fake server.
func New() *Server {
	return &Server{
		instances: map[string]*api.InstanceFull{},
		etags:     map[string]int{},
		files:     map[string][]byte{},
		Err:       map[string]error{},
		RootPool:  "default",
	}
}

func notFound(name string) error {
	return api.StatusErrorf(http.StatusNotFound, "Instance %q not found", name)
}

// call records the call and returns any injected error. Caller holds mu.
func (s *Server) call(method string) error {
	s.Calls = append(s.Calls, method)
	return s.Err[method]
}

func (s *Server) get(name string) (*api.InstanceFull, error) {
	inst, ok := s.instances[name]
	if !ok {
		return nil, notFound(name)
	}
	return inst, nil
}

// Instance returns a copy of an instance, for assertions.
func (s *Server) Instance(name string) (api.InstanceFull, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	inst, ok := s.instances[name]
	if !ok {
		return api.InstanceFull{}, false
	}
	return clone(inst), true
}

// SetIPv4 gives a running instance a DHCP address on the guest NIC that
// backs its eth0 device. Like a real VM, the guest names it enp5s0, and a
// second interface with another global address is present as a decoy.
func (s *Server) SetIPv4(name, addr string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	inst, ok := s.instances[name]
	if !ok {
		return
	}
	inst.State = &api.InstanceState{Network: map[string]api.InstanceStateNetwork{
		"lo": {Addresses: []api.InstanceStateNetworkAddress{
			{Family: "inet", Address: "127.0.0.1", Netmask: "8", Scope: "local"},
		}},
		"docker0": {Hwaddr: "02:42:00:00:00:01", Addresses: []api.InstanceStateNetworkAddress{
			{Family: "inet", Address: "172.17.0.1", Netmask: "16", Scope: "global"},
		}},
		"enp5s0": {Hwaddr: inst.Config["volatile.eth0.hwaddr"], Addresses: []api.InstanceStateNetworkAddress{
			{Family: "inet6", Address: "fe80::1", Netmask: "64", Scope: "link"},
			{Family: "inet", Address: addr, Netmask: "24", Scope: "global"},
		}},
	}}
}

// File returns a file pushed into an instance.
func (s *Server) File(instance, path string) ([]byte, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.files[instance+":"+path]
	return b, ok
}

// PutFile seeds a guest file for PullFile.
func (s *Server) PutFile(instance, path string, content []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.files[instance+":"+path] = content
}

func clone(in *api.InstanceFull) api.InstanceFull {
	out := *in
	out.Config = maps.Clone(in.Config)
	out.Devices = make(map[string]map[string]string, len(in.Devices))
	for k, v := range in.Devices {
		out.Devices[k] = maps.Clone(v)
	}
	return out
}

// GetInstancesFull implements incusx.API.
func (s *Server) GetInstancesFull(t api.InstanceType) ([]api.InstanceFull, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.call("GetInstancesFull"); err != nil {
		return nil, err
	}
	var out []api.InstanceFull
	for _, inst := range s.instances {
		if t == api.InstanceTypeAny || api.InstanceType(inst.Type) == t {
			out = append(out, clone(inst))
		}
	}
	return out, nil
}

// GetInstance implements incusx.API.
func (s *Server) GetInstance(name string) (*api.Instance, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.call("GetInstance"); err != nil {
		return nil, "", err
	}
	inst, err := s.get(name)
	if err != nil {
		return nil, "", err
	}
	c := clone(inst)
	return &c.Instance, strconv.Itoa(s.etags[name]), nil
}

// CreateInstance implements incusx.API. New instances are Stopped.
func (s *Server) CreateInstance(req api.InstancesPost) (incus.Operation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.call("CreateInstance"); err != nil {
		return nil, err
	}
	if _, ok := s.instances[req.Name]; ok {
		return nil, api.StatusErrorf(http.StatusConflict, "Instance %q already exists", req.Name)
	}
	inst := &api.InstanceFull{Instance: api.Instance{
		Name:       req.Name,
		Type:       string(req.Type),
		Status:     api.Stopped.String(),
		StatusCode: api.Stopped,
		Ephemeral:  req.Ephemeral,
		Profiles:   req.Profiles,
		Config:     maps.Clone(req.Config),
		Devices:    map[string]map[string]string{},
	}}
	for k, v := range req.Devices {
		inst.Devices[k] = maps.Clone(v)
	}
	if inst.Config == nil {
		inst.Config = map[string]string{}
	}
	inst.Config["volatile.base_image"] = "fake-" + req.Source.Alias
	if _, ok := req.Devices["eth0"]; ok {
		inst.Config["volatile.eth0.hwaddr"] = fmt.Sprintf("10:66:6a:00:00:%02x", len(s.instances)+1)
	}
	s.instances[req.Name] = inst
	s.etags[req.Name] = 1
	return done(nil), nil
}

// UpdateInstance implements incusx.API, enforcing the ETag.
func (s *Server) UpdateInstance(name string, put api.InstancePut, etag string) (incus.Operation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.call("UpdateInstance"); err != nil {
		return nil, err
	}
	inst, err := s.get(name)
	if err != nil {
		return nil, err
	}
	if etag != "" && etag != strconv.Itoa(s.etags[name]) {
		return nil, api.StatusErrorf(http.StatusPreconditionFailed, "ETag doesn't match")
	}
	inst.Config = maps.Clone(put.Config)
	inst.Devices = map[string]map[string]string{}
	for k, v := range put.Devices {
		inst.Devices[k] = maps.Clone(v)
	}
	inst.Profiles = put.Profiles
	inst.Ephemeral = put.Ephemeral
	s.etags[name]++
	return done(nil), nil
}

// UpdateInstanceState implements incusx.API (start and stop only).
func (s *Server) UpdateInstanceState(name string, st api.InstanceStatePut, _ string) (incus.Operation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.call("UpdateInstanceState:" + st.Action); err != nil {
		return nil, err
	}
	inst, err := s.get(name)
	if err != nil {
		return nil, err
	}
	switch st.Action {
	case "start":
		inst.StatusCode = api.Running
	case "stop":
		inst.StatusCode = api.Stopped
		inst.State = nil
		if inst.Ephemeral {
			delete(s.instances, name)
			delete(s.etags, name)
			return done(nil), nil
		}
	default:
		return nil, api.StatusErrorf(http.StatusBadRequest, "unsupported action %q", st.Action)
	}
	inst.Status = inst.StatusCode.String()
	return done(nil), nil
}

// DeleteInstance implements incusx.API. Like Incus, it refuses running instances.
func (s *Server) DeleteInstance(name string) (incus.Operation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.call("DeleteInstance"); err != nil {
		return nil, err
	}
	inst, err := s.get(name)
	if err != nil {
		return nil, err
	}
	if inst.StatusCode != api.Stopped {
		return nil, api.StatusErrorf(http.StatusBadRequest, "Instance is running")
	}
	delete(s.instances, name)
	delete(s.etags, name)
	return done(nil), nil
}

// ExecInstance implements incusx.API by calling s.Exec synchronously.
func (s *Server) ExecInstance(name string, req api.InstanceExecPost, args *incus.InstanceExecArgs) (incus.Operation, error) {
	s.mu.Lock()
	if err := s.call("ExecInstance"); err != nil {
		s.mu.Unlock()
		return nil, err
	}
	inst, err := s.get(name)
	if err == nil && inst.StatusCode != api.Running {
		err = api.StatusErrorf(http.StatusBadRequest, "Instance is not running")
	}
	fn := s.Exec
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}

	code := 0
	if fn != nil {
		code = fn(name, req, args)
	}
	if args != nil && args.DataDone != nil {
		close(args.DataDone)
	}
	return done(map[string]any{"return": float64(code)}), nil
}

// GetInstanceFile implements incusx.API.
func (s *Server) GetInstanceFile(name, path string) (io.ReadCloser, *incus.InstanceFileResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.call("GetInstanceFile"); err != nil {
		return nil, nil, err
	}
	if _, err := s.get(name); err != nil {
		return nil, nil, err
	}
	b, ok := s.files[name+":"+path]
	if !ok {
		return nil, nil, api.StatusErrorf(http.StatusNotFound, "file %q not found", path)
	}
	return io.NopCloser(bytes.NewReader(b)), &incus.InstanceFileResponse{Type: "file", Mode: 0o644}, nil
}

// CreateInstanceFile implements incusx.API.
func (s *Server) CreateInstanceFile(name, path string, args incus.InstanceFileArgs) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.call("CreateInstanceFile"); err != nil {
		return err
	}
	if _, err := s.get(name); err != nil {
		return err
	}
	b, err := io.ReadAll(args.Content)
	if err != nil {
		return err
	}
	s.files[name+":"+path] = b
	return nil
}

// GetProfile implements incusx.API: only "default", with a root disk on RootPool.
func (s *Server) GetProfile(name string) (*api.Profile, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.call("GetProfile"); err != nil {
		return nil, "", err
	}
	if name != "default" {
		return nil, "", api.StatusErrorf(http.StatusNotFound, "Profile %q not found", name)
	}
	p := &api.Profile{Name: "default", ProfilePut: api.ProfilePut{Devices: map[string]map[string]string{}}}
	if s.RootPool != "" {
		p.Devices["root"] = map[string]string{"type": "disk", "path": "/", "pool": s.RootPool}
	}
	return p, "1", nil
}

// Op is a fake operation. Wait returns Err; if Block is non-nil, Wait first
// blocks until it's closed or the context ends.
type Op struct {
	Meta  map[string]any
	Err   error
	Block chan struct{}

	mu        sync.Mutex
	cancelled bool
}

func done(meta map[string]any) *Op { return &Op{Meta: meta} }

// Cancelled reports whether Cancel was called.
func (o *Op) Cancelled() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.cancelled
}

// AddHandler implements incus.Operation.
func (o *Op) AddHandler(func(api.Operation)) (*incus.EventTarget, error) {
	return nil, fmt.Errorf("fake: AddHandler not supported")
}

// Cancel implements incus.Operation.
func (o *Op) Cancel() error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.cancelled = true
	return nil
}

// Get implements incus.Operation.
func (o *Op) Get() api.Operation { return api.Operation{Metadata: o.Meta} }

// GetWebsocket implements incus.Operation.
func (o *Op) GetWebsocket(string) (*websocket.Conn, error) {
	return nil, fmt.Errorf("fake: GetWebsocket not supported")
}

// RemoveHandler implements incus.Operation.
func (o *Op) RemoveHandler(*incus.EventTarget) error { return nil }

// Refresh implements incus.Operation.
func (o *Op) Refresh() error { return nil }

// Wait implements incus.Operation.
func (o *Op) Wait() error { return o.WaitContext(context.Background()) }

// WaitContext implements incus.Operation.
func (o *Op) WaitContext(ctx context.Context) error {
	if o.Block != nil {
		select {
		case <-o.Block:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return o.Err
}
