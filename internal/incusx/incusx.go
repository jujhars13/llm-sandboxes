// Package incusx is sandy's thin wrapper over the Incus Go client (ADR 0004).
//
// It adds what the raw client lacks: context deadlines on every operation,
// typed errors (ErrNotFound, ErrExists), exit codes from exec, and a narrow
// API interface so command logic can run against the fake in incusx/fake.
package incusx

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"
)

// Instance config keys sandy owns. Incus only allows free-form keys under user.*.
const (
	KeyManaged = "user.sandy.managed" // "true" on every instance sandy creates
	KeyIP      = "user.sandy.ip"      // static IPv4 from the sandbox file
	KeyStarted = "user.sandy.started" // RFC 3339 time of the last `up`
	KeyFile    = "user.sandy.file"    // path of the sandbox definition used
	KeyBuild   = "user.sandy.build"   // on build VMs: the image being built
	KeyProxy   = "user.sandy.proxy"   // proxy host:port, for execs without the config
)

// Default timeouts, used when the caller's context has no deadline.
const (
	DefaultTimeout = 2 * time.Minute
	CreateTimeout  = 5 * time.Minute
	ReadyTimeout   = 3 * time.Minute
)

var (
	// ErrNotFound means the instance (or file) doesn't exist.
	ErrNotFound = errors.New("not found")
	// ErrExists means an instance with that name already exists.
	ErrExists = errors.New("already exists")
)

// API is the subset of incus.InstanceServer that sandy uses. The real client
// satisfies it; incusx/fake implements it for tests.
type API interface {
	GetInstancesFull(instanceType api.InstanceType) ([]api.InstanceFull, error)
	GetInstance(name string) (*api.Instance, string, error)
	CreateInstance(instance api.InstancesPost) (incus.Operation, error)
	UpdateInstance(name string, instance api.InstancePut, ETag string) (incus.Operation, error)
	UpdateInstanceState(name string, state api.InstanceStatePut, ETag string) (incus.Operation, error)
	DeleteInstance(name string) (incus.Operation, error)
	ExecInstance(instanceName string, exec api.InstanceExecPost, args *incus.InstanceExecArgs) (incus.Operation, error)
	GetInstanceFile(instanceName string, path string) (io.ReadCloser, *incus.InstanceFileResponse, error)
	CreateInstanceFile(instanceName string, path string, args incus.InstanceFileArgs) error
	GetProfile(name string) (*api.Profile, string, error)
	CreateImage(image api.ImagesPost, args *incus.ImageCreateArgs) (incus.Operation, error)
	GetImageAlias(name string) (*api.ImageAliasesEntry, string, error)
	CreateImageAlias(alias api.ImageAliasesPost) error
	UpdateImageAlias(name string, alias api.ImageAliasesEntryPut, ETag string) error
}

var _ API = incus.InstanceServer(nil)

// Client wraps an API with timeouts and typed errors.
type Client struct {
	api API
}

// New wraps an existing API (the real client or a fake).
func New(a API) *Client { return &Client{api: a} }

// Connect opens the local Incus unix socket ($INCUS_SOCKET or the default path).
func Connect() (*Client, error) {
	c, err := incus.ConnectIncusUnix("", nil)
	if err != nil {
		return nil, fmt.Errorf("connect to incus: %w (is the user in incus-admin?)", err)
	}
	return New(c), nil
}

// withDefault returns ctx unchanged if it has a deadline, else adds d.
func withDefault(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	if _, ok := ctx.Deadline(); ok {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, d)
}

// wait waits for an operation, cancelling it if ctx ends first.
func wait(ctx context.Context, what string, op incus.Operation, err error) error {
	if err != nil {
		return wrap(what, err)
	}
	if err := op.WaitContext(ctx); err != nil {
		if ctx.Err() != nil {
			_ = op.Cancel() // best effort; not every operation is cancellable
			return fmt.Errorf("%s: %w", what, ctx.Err())
		}
		return wrap(what, err)
	}
	return nil
}

func isNotFound(err error) bool { return errors.Is(err, ErrNotFound) }

// wrap maps Incus HTTP status errors onto the package's sentinel errors.
func wrap(what string, err error) error {
	switch {
	case err == nil:
		return nil
	case api.StatusErrorCheck(err, http.StatusNotFound):
		return fmt.Errorf("%s: %w: %w", what, ErrNotFound, err)
	case api.StatusErrorCheck(err, http.StatusConflict):
		return fmt.Errorf("%s: %w: %w", what, ErrExists, err)
	default:
		return fmt.Errorf("%s: %w", what, err)
	}
}
