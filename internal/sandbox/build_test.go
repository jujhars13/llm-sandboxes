package sandbox

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"

	"github.com/jujhars13/llm-sandboxes/internal/config"
	"github.com/jujhars13/llm-sandboxes/internal/incusx"
)

// guest fakes the commands a build runs; cloudInit is the exit code of
// `cloud-init status --wait`. Commands are recorded in order.
type guest struct {
	cloudInit int
	hardening string // problems printed by the hardening check ("" = passes)
	cmds      []string
}

func (g *guest) exec(_ string, req api.InstanceExecPost, args *incus.InstanceExecArgs) int {
	cmd := strings.Join(req.Command, " ")
	g.cmds = append(g.cmds, cmd)
	if strings.HasPrefix(cmd, "cloud-init status") {
		if args != nil && args.Stdout != nil {
			_, _ = fmt.Fprintf(args.Stdout, "status: done (code %d)\n", g.cloudInit)
		}
		return g.cloudInit
	}
	if strings.Contains(cmd, "problem()") && g.hardening != "" {
		if args != nil && args.Stdout != nil {
			_, _ = fmt.Fprint(args.Stdout, g.hardening)
		}
		return 1
	}
	return 0
}

func (g *guest) ran(substr string) bool {
	for _, c := range g.cmds {
		if strings.Contains(c, substr) {
			return true
		}
	}
	return false
}

func TestBuildBaseLayer(t *testing.T) {
	e := setup(t)
	g := &guest{}
	e.srv.Exec = g.exec
	p := &fakeProxy{}
	e.m.Proxy = p
	vm := BuildVMName("sandy-base")
	e.srv.PutFile(vm, "/var/log/cloud-init-output.log", []byte("all good\n"))

	var created api.InstanceFull
	e.srv.Exec = func(name string, req api.InstanceExecPost, args *incus.InstanceExecArgs) int {
		created, _ = e.srv.Instance(name)
		return g.exec(name, req, args)
	}

	res, err := e.m.Build(context.Background(), "sandy-base", BuildOptions{})
	if err != nil {
		t.Fatalf("%v\nlog:\n%s", err, e.log)
	}
	if p.calls != 1 {
		t.Errorf("proxy.Up calls = %d", p.calls)
	}
	if res.Dated != "sandy-base/20261205-1000" || res.Alias != "sandy-base" {
		t.Errorf("result = %+v", res)
	}

	// The build VM: user-data, build IP, managed and marked as a build.
	if created.Config["cloud-init.user-data"] != "#cloud-config\n" ||
		created.Config[incusx.KeyBuild] != "sandy-base" ||
		created.Config[incusx.KeyManaged] != "true" ||
		created.Devices["eth0"]["ipv4.address"] != "10.88.0.2" ||
		created.Config["limits.cpu"] != "4" {
		t.Errorf("build VM = %+v / %+v", created.Config, created.Devices)
	}
	if created.Config["volatile.base_image"] != "fake-ubuntu/26.04/cloud" {
		t.Errorf("base image = %q", created.Config["volatile.base_image"])
	}

	// Base layers don't re-arm cloud-init; every layer is finalised.
	if g.ran("rm -f /etc/cloud/cloud-init.disabled") {
		t.Error("base layer should not re-arm cloud-init")
	}
	if !g.ran("touch /etc/cloud/cloud-init.disabled") || !g.ran("truncate -s 0 /etc/machine-id") || !g.ran("truncate -s 0 /var/log/audit/audit.log") {
		t.Errorf("not finalised: %q", g.cmds)
	}

	// Published under both aliases, with properties.
	img, ok := e.srv.Image("sandy-base")
	dated, okd := e.srv.Image(res.Dated)
	if !ok || !okd || img.Fingerprint != res.Fingerprint || dated.Fingerprint != res.Fingerprint {
		t.Fatalf("aliases: %v %v %+v", ok, okd, img)
	}
	for k, want := range map[string]string{
		PropImage:  "sandy-base",
		PropSource: "images:ubuntu/26.04/cloud",
		PropBuilt:  "2026-12-05T10:00:00Z",
	} {
		if img.Properties[k] != want {
			t.Errorf("%s = %q, want %q", k, img.Properties[k], want)
		}
	}
	if len(img.Properties[PropCloudInit]) != 64 {
		t.Errorf("cloud-init hash = %q", img.Properties[PropCloudInit])
	}

	// Build VM gone, logs kept.
	if _, ok := e.srv.Instance(vm); ok {
		t.Error("build VM not deleted")
	}
	b, err := os.ReadFile(filepath.Join(res.LogDir, "cloud-init-output.log")) //nolint:gosec // test dir
	if err != nil || string(b) != "all good\n" {
		t.Errorf("output log: %q, %v", b, err)
	}
}

func TestBuildFromLayer(t *testing.T) {
	e := setup(t)
	g := &guest{}
	e.srv.Exec = g.exec

	_, err := e.m.Build(context.Background(), "sandy-default", BuildOptions{})
	if err == nil || !strings.Contains(err.Error(), "run `sandy build sandy-base` first") {
		t.Fatalf("unbuilt parent: err = %v", err)
	}
	if _, ok := e.srv.Instance(BuildVMName("sandy-default")); ok {
		t.Error("build VM created although the parent is missing")
	}

	e.srv.AddImage("sandy-base", strings.Repeat("ab", 32))
	e.srv.Calls = nil
	res, err := e.m.Build(context.Background(), "sandy-default", BuildOptions{})
	if err != nil {
		t.Fatalf("%v\nlog:\n%s", err, e.log)
	}
	if !g.ran("users: []") || !g.ran("rm -f /etc/cloud/cloud-init.disabled") || !g.ran("cloud-init clean --logs") {
		t.Errorf("cloud-init not re-armed: %q", g.cmds)
	}
	// Re-arm, then a reboot before waiting on cloud-init.
	var states []string
	for _, c := range e.srv.Calls {
		if strings.HasPrefix(c, "UpdateInstanceState:") {
			states = append(states, strings.TrimPrefix(c, "UpdateInstanceState:"))
		}
	}
	if got := strings.Join(states, ","); !strings.HasPrefix(got, "start,stop,start,stop") {
		t.Errorf("state changes = %s", got)
	}
	img, _ := e.srv.Image("sandy-default")
	if img.Properties[PropParent] != strings.Repeat("ab", 32) || img.Properties[PropSource] != "sandy-base" {
		t.Errorf("properties = %v", img.Properties)
	}
	if res.Fingerprint == "" {
		t.Error("no fingerprint")
	}
}

func TestBuildFailsOnDegradedCloudInit(t *testing.T) {
	for _, keep := range []bool{false, true} {
		t.Run(fmt.Sprintf("keep=%v", keep), func(t *testing.T) {
			e := setup(t)
			g := &guest{cloudInit: 2}
			e.srv.Exec = g.exec
			vm := BuildVMName("sandy-base")

			_, err := e.m.Build(context.Background(), "sandy-base", BuildOptions{KeepFailed: keep})
			if err == nil || !strings.Contains(err.Error(), "degraded") {
				t.Fatalf("err = %v", err)
			}
			if g.ran("cloud-init.disabled") {
				t.Error("finalised after a failed cloud-init")
			}
			if _, ok := e.srv.Image("sandy-base"); ok {
				t.Error("published after a failed build")
			}
			if _, ok := e.srv.Instance(vm); ok != keep {
				t.Errorf("build VM exists = %v, want %v", ok, keep)
			}
			status, _ := filepath.Glob(filepath.Join(e.m.StateDir, "builds", "sandy-base", "*", "cloud-init-status.txt"))
			if len(status) != 1 {
				t.Errorf("status log not saved: %v", status)
			}

			// The next build clears the kept VM and succeeds.
			g.cloudInit = 0
			if _, err := e.m.Build(context.Background(), "sandy-base", BuildOptions{}); err != nil {
				t.Fatalf("rebuild: %v", err)
			}
		})
	}
}

func TestBuildRefusesForeignInstance(t *testing.T) {
	e := setup(t)
	if _, err := e.srv.CreateInstance(api.InstancesPost{Name: BuildVMName("sandy-base"), Type: api.InstanceTypeVM}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.m.Build(context.Background(), "sandy-base", BuildOptions{}); !errors.Is(err, ErrNotManaged) {
		t.Fatalf("err = %v, want ErrNotManaged", err)
	}
}

func TestBuildNeedsBuildIP(t *testing.T) {
	e := setup(t)
	e.m.Config.Global.Network.BuildIP = config.Addr{}
	if _, err := e.m.Build(context.Background(), "sandy-base", BuildOptions{}); err == nil || !strings.Contains(err.Error(), "build_ip") {
		t.Fatalf("err = %v", err)
	}
}

func TestBuildVMSizeUsesSmallestDisk(t *testing.T) {
	gib := func(n uint64) config.ByteSize { return config.ByteSize{Bytes: n << 30, Raw: fmt.Sprintf("%dGiB", n)} }
	got := buildVMSize(map[string]config.Size{
		"default": {CPU: 4, Memory: config.ByteSize{Raw: "8GiB"}, Disk: gib(30)},
		"small":   {CPU: 2, Memory: config.ByteSize{Raw: "4GiB"}, Disk: gib(20)},
		"big":     {CPU: 8, Memory: config.ByteSize{Raw: "16GiB"}, Disk: gib(60)},
	})
	if got.CPU != 4 || got.Memory.Raw != "8GiB" || got.Disk.Raw != "20GiB" {
		t.Errorf("got %+v", got)
	}
	if got := buildVMSize(nil); got.Disk.Raw != "10GiB" || got.CPU != 2 {
		t.Errorf("no sizes: %+v", got)
	}
}

func TestBuildFailsHardeningCheck(t *testing.T) {
	e := setup(t)
	g := &guest{hardening: "- the default ubuntu user exists\n- sudo is installed (/usr/bin/sudo)\n"}
	e.srv.Exec = g.exec
	_, err := e.m.Build(context.Background(), "sandy-base", BuildOptions{})
	if err == nil || !strings.Contains(err.Error(), "hardening") || !strings.Contains(err.Error(), "sudo is installed") {
		t.Fatalf("err = %v", err)
	}
	if g.ran("cloud-init.disabled") {
		t.Error("finalised after a failed hardening check")
	}
	if _, ok := e.srv.Image("sandy-base"); ok {
		t.Error("published an image that fails the hardening check")
	}
}
