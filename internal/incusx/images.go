package incusx

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/lxc/incus/v7/shared/api"
)

// PublishTimeout bounds a publish (M0: ~70 s for a 1.9 GiB VM on a dir pool).
const PublishTimeout = 20 * time.Minute

// Remotes sandy understands in a `base:` image reference ("images:ubuntu/26.04/cloud").
var remotes = map[string]ImageSource{
	"images": {Server: "https://images.linuxcontainers.org", Protocol: "simplestreams"},
}

// ImageSource says where an instance's image comes from: a local alias
// (Server empty) or an alias on a remote image server.
type ImageSource struct {
	Server   string
	Protocol string // "simplestreams" or "incus"
	Alias    string
}

// String is the reference as a user would write it.
func (s ImageSource) String() string {
	for name, r := range remotes {
		if r.Server == s.Server && s.Server != "" {
			return name + ":" + s.Alias
		}
	}
	return s.Alias
}

// ParseImageRef parses "remote:alias" (known remotes only) or a local alias.
func ParseImageRef(ref string) (ImageSource, error) {
	remote, alias, ok := strings.Cut(ref, ":")
	if !ok {
		if ref == "" {
			return ImageSource{}, fmt.Errorf("empty image reference")
		}
		return ImageSource{Alias: ref}, nil
	}
	r, known := remotes[remote]
	if !known || alias == "" {
		return ImageSource{}, fmt.Errorf("image %q: unknown remote %q (known: images)", ref, remote)
	}
	r.Alias = alias
	return r, nil
}

// Publish publishes a stopped instance as a new image with the given
// properties and aliases, and returns its fingerprint.
func (c *Client) Publish(ctx context.Context, instance string, props map[string]string, aliases ...string) (string, error) {
	ctx, cancel := withDefault(ctx, PublishTimeout)
	defer cancel()
	req := api.ImagesPost{
		Source:   &api.ImagesPostSource{Type: "instance", Name: instance},
		ImagePut: api.ImagePut{Properties: props},
	}
	for _, a := range aliases {
		req.Aliases = append(req.Aliases, api.ImageAlias{Name: a})
	}
	op, err := c.api.CreateImage(req, nil)
	if err := wait(ctx, "publish "+instance, op, err); err != nil {
		return "", err
	}
	fp, _ := op.Get().Metadata["fingerprint"].(string)
	if fp == "" {
		return "", fmt.Errorf("publish %s: no fingerprint in the operation result", instance)
	}
	return fp, nil
}

// ImageAlias returns the fingerprint an alias points at, or ErrNotFound.
func (c *Client) ImageAlias(_ context.Context, name string) (string, error) {
	a, _, err := c.api.GetImageAlias(name)
	if err != nil {
		return "", wrap("image alias "+name, err)
	}
	return a.Target, nil
}

// SetAlias points an alias at a fingerprint, creating it if needed.
func (c *Client) SetAlias(_ context.Context, name, fingerprint, description string) error {
	_, etag, err := c.api.GetImageAlias(name)
	if err == nil {
		return wrap("update alias "+name, c.api.UpdateImageAlias(name, api.ImageAliasesEntryPut{Target: fingerprint, Description: description}, etag))
	}
	if err := wrap("image alias "+name, err); !isNotFound(err) {
		return err
	}
	return wrap("create alias "+name, c.api.CreateImageAlias(api.ImageAliasesPost{
		ImageAliasesEntry: api.ImageAliasesEntry{Name: name, ImageAliasesEntryPut: api.ImageAliasesEntryPut{Target: fingerprint, Description: description}},
	}))
}
