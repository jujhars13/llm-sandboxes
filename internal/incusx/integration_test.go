//go:build integration

package incusx

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestIntegrationLifecycle drives a real VM through create → start → ready →
// exec → files → hot-add mount → list → delete.
//
// Needs the local Incus socket (incus-admin group), the sandybr0 bridge and a
// local VM image: SANDY_IT_IMAGE (default "m0-derived/test").
func TestIntegrationLifecycle(t *testing.T) {
	c, err := Connect()
	if err != nil {
		t.Skip(err)
	}
	image := os.Getenv("SANDY_IT_IMAGE")
	if image == "" {
		image = "m0-derived/test"
	}
	name := fmt.Sprintf("sandy-it-%d", time.Now().Unix()%100000)
	const ip = "10.88.0.250"

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()

	err = c.Create(ctx, Spec{
		Name:     name,
		Image:    image,
		Profiles: []string{"default"},
		Config:   map[string]string{"limits.cpu": "1", "limits.memory": "1GiB", KeyIP: ip},
		Devices: Devices{
			"eth0": {"type": "nic", "network": "sandybr0", "name": "eth0", "ipv4.address": ip},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if err := c.Delete(ctx, name); err != nil {
			t.Errorf("cleanup: %v (delete %s by hand)", err, name)
		}
	})

	if err := c.Start(ctx, name); err != nil {
		t.Fatal(err)
	}
	t0 := time.Now()
	if err := c.WaitReady(ctx, name); err != nil {
		t.Fatal(err)
	}
	t.Logf("ready in %v", time.Since(t0).Round(time.Second))

	// Exec as the agent uid with env and cwd; non-zero exit is not an error.
	var out bytes.Buffer
	code, err := c.Exec(ctx, name, ExecSpec{
		Command: []string{"sh", "-c", `echo "$(id -u):$PWD:$SANDY_IT"; exit 7`},
		Env:     map[string]string{"SANDY_IT": "hello"},
		User:    1000, Group: 1000, Cwd: "/tmp",
		Stdout: &out,
	})
	if err != nil {
		t.Fatal(err)
	}
	if code != 7 || strings.TrimSpace(out.String()) != "1000:/tmp:hello" {
		t.Errorf("exec: code=%d out=%q", code, out.String())
	}

	// Files.
	if err := c.PushFile(ctx, name, "/tmp/sandy-it", []byte("pushed"), FileMeta{UID: 1000, GID: 1000, Mode: 0o600}); err != nil {
		t.Fatal(err)
	}
	var pulled bytes.Buffer
	if err := c.PullFile(ctx, name, "/tmp/sandy-it", &pulled); err != nil {
		t.Fatal(err)
	}
	if pulled.String() != "pushed" {
		t.Errorf("pulled %q", pulled.String())
	}

	// Hot-add a read-only virtiofs share on the running VM.
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "marker"), []byte("from-host"), 0o644); err != nil {
		t.Fatal(err)
	}
	err = c.UpdateDevices(ctx, name, func(d Devices) error {
		d["it"] = map[string]string{"type": "disk", "source": dir, "path": "/mnt/it", "readonly": "true", "io.bus": "virtiofs"}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	out.Reset()
	// The guest agent mounts hot-plugged shares asynchronously; poll briefly.
	for range 15 {
		out.Reset()
		code, err = c.Exec(ctx, name, ExecSpec{Command: []string{"cat", "/mnt/it/marker"}, Stdout: &out})
		if err == nil && code == 0 {
			break
		}
		time.Sleep(time.Second)
	}
	if out.String() != "from-host" {
		t.Errorf("hot-added share: code=%d out=%q err=%v", code, out.String(), err)
	}

	// List finds it, managed, with the static IP.
	var found *Instance
	for range 30 {
		list, err := c.List(ctx, true)
		if err != nil {
			t.Fatal(err)
		}
		for i := range list {
			if list[i].Name == name {
				found = &list[i]
			}
		}
		if found != nil && found.IPv4 != "" {
			break
		}
		time.Sleep(time.Second)
	}
	if found == nil || !found.Running() || found.IPv4 != ip || found.Config[KeyIP] != ip {
		t.Errorf("list: %+v", found)
	}
}
