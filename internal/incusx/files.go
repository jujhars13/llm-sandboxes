package incusx

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"

	incus "github.com/lxc/incus/v7/client"
)

// FileMeta is the ownership and mode of a pushed file.
type FileMeta struct {
	UID, GID int64
	Mode     os.FileMode
}

// PullFile copies a guest file into w.
func (c *Client) PullFile(_ context.Context, name, path string, w io.Writer) error {
	rc, resp, err := c.api.GetInstanceFile(name, path)
	if err != nil {
		return wrap(fmt.Sprintf("pull %s:%s", name, path), err)
	}
	defer func() { _ = rc.Close() }()
	if resp != nil && resp.Type != "" && resp.Type != "file" {
		return fmt.Errorf("pull %s:%s: is a %s, not a file", name, path, resp.Type)
	}
	if _, err := io.Copy(w, rc); err != nil {
		return fmt.Errorf("pull %s:%s: %w", name, path, err)
	}
	return nil
}

// PushFile writes content to a guest path, replacing any existing file.
func (c *Client) PushFile(_ context.Context, name, path string, content []byte, m FileMeta) error {
	err := c.api.CreateInstanceFile(name, path, incus.InstanceFileArgs{
		Content:   bytes.NewReader(content),
		UID:       m.UID,
		GID:       m.GID,
		Mode:      int(m.Mode.Perm()),
		Type:      "file",
		WriteMode: "overwrite",
	})
	return wrap(fmt.Sprintf("push %s:%s", name, path), err)
}
