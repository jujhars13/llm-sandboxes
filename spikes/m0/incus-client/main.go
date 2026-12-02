package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"time"

	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"
)

const secret = "sk-SPIKE-7f3a9c1e5b"

type nopCloser struct{ io.Writer }

func (nopCloser) Close() error { return nil }

func must(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "ERR:", err)
		os.Exit(1)
	}
}

func main() {
	c, err := incus.ConnectIncusUnix("", nil)
	must(err)
	srv, _, err := c.GetServer()
	must(err)
	fmt.Println("server:", srv.Environment.ServerVersion, "api ext:", len(srv.APIExtensions))

	name := os.Args[1]

	// exec non-interactive with env
	var out, errb bytes.Buffer
	op, err := c.ExecInstance(name, api.InstanceExecPost{
		Command:     []string{"sh", "-c", "echo SECRET=$SANDY_TEST; id -u; tty || true"},
		Environment: map[string]string{"SANDY_TEST": secret},
		User:        1000, Group: 1000, Cwd: "/tmp",
		WaitForWS: true,
	}, &incus.InstanceExecArgs{Stdout: nopCloser{&out}, Stderr: nopCloser{&errb}, DataDone: make(chan bool)})
	must(err)
	must(op.Wait())
	fmt.Printf("exec plain: %q stderr=%q rc=%v\n", out.String(), errb.String(), op.Get().Metadata["return"])
	meta, _ := json.Marshal(op.Get())
	fmt.Println("op metadata contains secret:", bytes.Contains(meta, []byte(secret)))

	// exec interactive (PTY) with window size
	out.Reset()
	done := make(chan bool)
	op, err = c.ExecInstance(name, api.InstanceExecPost{
		Command:     []string{"sh", "-c", "tty; stty size; echo SECRET=$SANDY_TEST"},
		Environment: map[string]string{"SANDY_TEST": secret, "TERM": "xterm-256color"},
		Interactive: true, Width: 132, Height: 40,
		User: 1000, Group: 1000,
		WaitForWS: true,
	}, &incus.InstanceExecArgs{Stdin: io.NopCloser(bytes.NewReader(nil)), Stdout: nopCloser{&out}, DataDone: done})
	must(err)
	must(op.Wait())
	<-done
	fmt.Printf("exec pty: %q\n", out.String())
	meta, _ = json.Marshal(op.Get())
	fmt.Println("op metadata contains secret:", bytes.Contains(meta, []byte(secret)))

	// file push + pull
	must(c.CreateInstanceFile(name, "/tmp/spike.txt", incus.InstanceFileArgs{Content: bytes.NewReader([]byte("hello")), UID: 1000, GID: 1000, Mode: 0o600, Type: "file", WriteMode: "overwrite"}))
	rc, st, err := c.GetInstanceFile(name, "/tmp/spike.txt")
	must(err)
	b, _ := io.ReadAll(rc)
	fmt.Printf("file pull: %q uid=%d mode=%o\n", b, st.UID, st.Mode)
	rc, _, err = c.GetInstanceFile(name, "/etc/os-release")
	must(err)
	b, _ = io.ReadAll(rc)
	fmt.Println("pull os-release bytes:", len(b))

	// instance config must not contain secret
	inst, _, err := c.GetInstance(name)
	must(err)
	ib, _ := json.Marshal(inst)
	fmt.Println("instance config contains secret:", bytes.Contains(ib, []byte(secret)))

	// create + start + delete a second VM from the cached image via the client
	if len(os.Args) > 2 {
		t0 := time.Now()
		req := api.InstancesPost{
			Name: os.Args[2], Type: api.InstanceTypeVM,
			Source: api.InstanceSource{Type: "image", Alias: "ubuntu/26.04/cloud", Server: "https://images.linuxcontainers.org", Protocol: "simplestreams"},
			InstancePut: api.InstancePut{
				Config:  map[string]string{"limits.cpu": "1", "limits.memory": "1GiB"},
				Devices: map[string]map[string]string{"eth0": {"type": "nic", "network": "sandybr0", "ipv4.address": "10.88.0.51"}},
			},
		}
		op, err := c.CreateInstance(req)
		must(err)
		must(op.Wait())
		op, err = c.UpdateInstanceState(os.Args[2], api.InstanceStatePut{Action: "start", Timeout: -1}, "")
		must(err)
		must(op.Wait())
		fmt.Println("created+started", os.Args[2], "in", time.Since(t0).Round(time.Second))
		op, err = c.UpdateInstanceState(os.Args[2], api.InstanceStatePut{Action: "stop", Force: true, Timeout: -1}, "")
		must(err)
		must(op.Wait())
		op, err = c.DeleteInstance(os.Args[2])
		must(err)
		must(op.Wait())
		fmt.Println("deleted", os.Args[2])
	}
}
