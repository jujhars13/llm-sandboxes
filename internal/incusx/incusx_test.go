package incusx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"

	"github.com/jujhars13/llm-sandboxes/internal/incusx/fake"
)

func newTest(t *testing.T) (*Client, *fake.Server) {
	t.Helper()
	readyInterval = time.Millisecond
	srv := fake.New()
	return New(srv), srv
}

func mustCreate(t *testing.T, c *Client, name string, start bool) {
	t.Helper()
	ctx := context.Background()
	spec := Spec{Name: name, Image: "sandy-default", Devices: Devices{
		"eth0": {"type": "nic", "network": "sandybr0", "name": "eth0"},
	}}
	if err := c.Create(ctx, spec); err != nil {
		t.Fatal(err)
	}
	if start {
		if err := c.Start(ctx, name); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCreateSetsManagedAndKeepsInput(t *testing.T) {
	c, srv := newTest(t)
	cfg := map[string]string{"limits.cpu": "4", KeyIP: "10.88.0.21"}
	spec := Spec{
		Name:     "proj1",
		Image:    "sandy-default",
		Profiles: []string{"default"},
		Config:   cfg,
		Devices: Devices{
			"eth0": {"type": "nic", "network": "sandybr0", "ipv4.address": "10.88.0.21"},
			"work": {"type": "disk", "source": "/home/u/code/proj1", "path": "/work", "io.bus": "virtiofs"},
		},
	}
	if err := c.Create(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	if _, ok := cfg[KeyManaged]; ok {
		t.Error("Create mutated the caller's Config map")
	}
	inst, ok := srv.Instance("proj1")
	if !ok {
		t.Fatal("instance not created")
	}
	if inst.Config[KeyManaged] != "true" || inst.Config["limits.cpu"] != "4" {
		t.Errorf("config = %v", inst.Config)
	}
	if inst.Type != string(api.InstanceTypeVM) {
		t.Errorf("type = %q, want virtual-machine", inst.Type)
	}
	if inst.Devices["work"]["io.bus"] != "virtiofs" {
		t.Errorf("devices = %v", inst.Devices)
	}
}

func TestCreateDuplicateIsErrExists(t *testing.T) {
	c, _ := newTest(t)
	mustCreate(t, c, "proj1", false)
	err := c.Create(context.Background(), Spec{Name: "proj1", Image: "x"})
	if !errors.Is(err, ErrExists) {
		t.Fatalf("err = %v, want ErrExists", err)
	}
}

func TestNotFoundIsTyped(t *testing.T) {
	c, _ := newTest(t)
	ctx := context.Background()
	checks := map[string]error{
		"Get":       func() error { _, err := c.Get(ctx, "nope"); return err }(),
		"Start":     c.Start(ctx, "nope"),
		"Delete":    c.Delete(ctx, "nope"),
		"SetConfig": c.SetConfig(ctx, "nope", map[string]string{"a": "b"}),
		"PullFile":  c.PullFile(ctx, "nope", "/etc/hostname", io.Discard),
	}
	for name, err := range checks {
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: err = %v, want ErrNotFound", name, err)
		}
	}
}

func TestDeleteStopsRunningInstanceFirst(t *testing.T) {
	c, srv := newTest(t)
	mustCreate(t, c, "proj1", true)
	srv.Calls = nil
	if err := c.Delete(context.Background(), "proj1"); err != nil {
		t.Fatal(err)
	}
	want := []string{"GetInstance", "UpdateInstanceState:stop", "DeleteInstance"}
	if !slices.Equal(srv.Calls, want) {
		t.Errorf("calls = %v, want %v", srv.Calls, want)
	}
	if _, ok := srv.Instance("proj1"); ok {
		t.Error("instance still exists")
	}
}

func TestListFiltersSortsAndFindsIPv4(t *testing.T) {
	c, srv := newTest(t)
	ctx := context.Background()
	mustCreate(t, c, "zeta", true)
	mustCreate(t, c, "alpha", false)
	// An instance sandy didn't create.
	if _, err := srv.CreateInstance(api.InstancesPost{Name: "other", Type: api.InstanceTypeVM}); err != nil {
		t.Fatal(err)
	}
	srv.SetIPv4("zeta", "10.88.0.30")

	all, err := c.List(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := names(all); !slices.Equal(got, []string{"alpha", "other", "zeta"}) {
		t.Errorf("all = %v", got)
	}

	managed, err := c.List(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if got := names(managed); !slices.Equal(got, []string{"alpha", "zeta"}) {
		t.Errorf("managed = %v", got)
	}
	z := managed[1]
	if !z.Running() || z.IPv4 != "10.88.0.30" {
		t.Errorf("zeta = %+v, want running with 10.88.0.30 from the eth0 MAC's interface", z)
	}
	if managed[0].IPv4 != "" || managed[0].Running() {
		t.Errorf("alpha = %+v, want stopped with no IP", managed[0])
	}
}

func TestNICIPv4WithoutMACFallsBackToFirstGlobal(t *testing.T) {
	nets := map[string]api.InstanceStateNetwork{
		"lo":     {Addresses: []api.InstanceStateNetworkAddress{{Family: "inet", Address: "127.0.0.1", Scope: "local"}}},
		"enp5s0": {Addresses: []api.InstanceStateNetworkAddress{{Family: "inet", Address: "10.88.0.9", Scope: "global"}}},
	}
	if got := nicIPv4(nets, ""); got != "10.88.0.9" {
		t.Errorf("got %q", got)
	}
	if got := nicIPv4(nets, "aa:bb:cc:dd:ee:ff"); got != "" {
		t.Errorf("unknown MAC should give no IP, got %q", got)
	}
}

func names(is []Instance) []string {
	out := make([]string, len(is))
	for i, in := range is {
		out[i] = in.Name
	}
	return out
}

func TestSetConfigSetsAndRemoves(t *testing.T) {
	c, srv := newTest(t)
	mustCreate(t, c, "proj1", false)
	ctx := context.Background()
	if err := c.SetConfig(ctx, "proj1", map[string]string{KeyStarted: "2026-12-05T10:00:00Z", KeyIP: "10.88.0.21"}); err != nil {
		t.Fatal(err)
	}
	if err := c.SetConfig(ctx, "proj1", map[string]string{KeyIP: ""}); err != nil {
		t.Fatal(err)
	}
	inst, _ := srv.Instance("proj1")
	if inst.Config[KeyStarted] != "2026-12-05T10:00:00Z" {
		t.Errorf("started = %q", inst.Config[KeyStarted])
	}
	if _, ok := inst.Config[KeyIP]; ok {
		t.Error("empty value should delete the key")
	}
	if inst.Config[KeyManaged] != "true" {
		t.Error("SetConfig dropped existing keys")
	}
}

func TestUpdateDevicesHotAddAndToggle(t *testing.T) {
	c, srv := newTest(t)
	mustCreate(t, c, "proj1", true)
	ctx := context.Background()
	err := c.UpdateDevices(ctx, "proj1", func(d Devices) error {
		d["data"] = map[string]string{"type": "disk", "source": "/srv/data", "path": "/data", "readonly": "true", "io.bus": "virtiofs"}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	err = c.UpdateDevices(ctx, "proj1", func(d Devices) error {
		d["data"]["readonly"] = "false"
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	inst, _ := srv.Instance("proj1")
	if inst.Devices["data"]["readonly"] != "false" {
		t.Errorf("devices = %v", inst.Devices)
	}

	boom := errors.New("refused")
	err = c.UpdateDevices(ctx, "proj1", func(Devices) error { return boom })
	if !errors.Is(err, boom) {
		t.Errorf("err = %v, want the callback's error", err)
	}
}

func TestExecPassesSpecAndReturnsExitCode(t *testing.T) {
	c, srv := newTest(t)
	mustCreate(t, c, "proj1", true)
	var got api.InstanceExecPost
	srv.Exec = func(_ string, req api.InstanceExecPost, args *incus.InstanceExecArgs) int {
		got = req
		in, _ := io.ReadAll(args.Stdin)
		_, _ = fmt.Fprintf(args.Stdout, "out:%s", in)
		_, _ = fmt.Fprint(args.Stderr, "err")
		return 3
	}
	var stdout, stderr bytes.Buffer
	code, err := c.Exec(context.Background(), "proj1", ExecSpec{
		Command: []string{"codex", "--full-auto"},
		Env:     map[string]string{"HOME": "/home/agent", "OPENAI_API_KEY": "sk-test"},
		User:    1000, Group: 1000, Cwd: "/work",
		Stdin:  strings.NewReader("hi"),
		Stdout: &stdout, Stderr: &stderr,
	})
	if err != nil {
		t.Fatal(err)
	}
	if code != 3 {
		t.Errorf("code = %d, want 3 (non-zero exit is not an error)", code)
	}
	if stdout.String() != "out:hi" || stderr.String() != "err" {
		t.Errorf("stdout=%q stderr=%q", stdout.String(), stderr.String())
	}
	if got.User != 1000 || got.Group != 1000 || got.Cwd != "/work" || !got.WaitForWS {
		t.Errorf("req = %+v", got)
	}
	if got.Environment["OPENAI_API_KEY"] != "sk-test" || slices.Contains(got.Command, "sk-test") {
		t.Errorf("secret must travel in Environment only: %+v", got)
	}
}

func TestExecInteractiveSetsSize(t *testing.T) {
	c, srv := newTest(t)
	mustCreate(t, c, "proj1", true)
	var got api.InstanceExecPost
	var control bool
	srv.Exec = func(_ string, req api.InstanceExecPost, args *incus.InstanceExecArgs) int {
		got, control = req, args.Control != nil
		return 0
	}
	resize := make(chan WindowSize)
	_, err := c.Exec(context.Background(), "proj1", ExecSpec{
		Command: []string{"bash", "-l"}, Interactive: true,
		Size: WindowSize{Width: 132, Height: 40}, Resize: resize,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !got.Interactive || got.Width != 132 || got.Height != 40 {
		t.Errorf("req = %+v", got)
	}
	if !control {
		t.Error("interactive exec with Resize should install a control handler")
	}
}

func TestExecNilStreamsAreSafe(t *testing.T) {
	c, srv := newTest(t)
	mustCreate(t, c, "proj1", true)
	srv.Exec = func(_ string, _ api.InstanceExecPost, args *incus.InstanceExecArgs) int {
		if _, err := io.ReadAll(args.Stdin); err != nil {
			t.Error(err)
		}
		_, _ = fmt.Fprint(args.Stdout, "dropped")
		return 0
	}
	if _, err := c.Exec(context.Background(), "proj1", ExecSpec{Command: []string{"true"}}); err != nil {
		t.Fatal(err)
	}
}

type recorder struct{ msgs []api.InstanceExecControl }

func (r *recorder) WriteJSON(v any) error {
	r.msgs = append(r.msgs, v.(api.InstanceExecControl))
	return nil
}

func TestControlLoopForwardsResizes(t *testing.T) {
	var r recorder
	resize := make(chan WindowSize, 2)
	resize <- WindowSize{Width: 80, Height: 24}
	resize <- WindowSize{Width: 200, Height: 50}
	close(resize)
	controlLoop(&r, resize, make(chan struct{}))

	if len(r.msgs) != 2 {
		t.Fatalf("got %d messages, want 2", len(r.msgs))
	}
	m := r.msgs[1]
	if m.Command != "window-resize" || m.Args["width"] != "200" || m.Args["height"] != "50" {
		t.Errorf("msg = %+v", m)
	}
}

func TestControlLoopStopsOnDone(t *testing.T) {
	done := make(chan struct{})
	close(done)
	finished := make(chan struct{})
	go func() {
		controlLoop(&recorder{}, make(chan WindowSize), done)
		close(finished)
	}()
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("controlLoop didn't return after done")
	}
}

func TestWaitCancelsOperationOnDeadline(t *testing.T) {
	op := &fake.Op{Block: make(chan struct{})}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	err := wait(ctx, "start x", op, nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want DeadlineExceeded", err)
	}
	if !op.Cancelled() {
		t.Error("operation should be cancelled when the deadline passes")
	}
}

func TestWaitReadyRetriesUntilAgentAnswers(t *testing.T) {
	c, srv := newTest(t)
	mustCreate(t, c, "proj1", true)
	attempts := 0
	srv.Exec = func(string, api.InstanceExecPost, *incus.InstanceExecArgs) int {
		attempts++
		if attempts < 2 {
			return 1
		}
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := c.WaitReady(ctx, "proj1"); err != nil {
		t.Fatal(err)
	}
	if attempts != 2 {
		t.Errorf("attempts = %d, want 2", attempts)
	}
}

func TestWaitReadyGivesUp(t *testing.T) {
	c, srv := newTest(t)
	mustCreate(t, c, "proj1", true)
	srv.Exec = func(string, api.InstanceExecPost, *incus.InstanceExecArgs) int { return 1 }
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := c.WaitReady(ctx, "proj1"); !errors.Is(err, ErrNotReady) {
		t.Fatalf("err = %v, want ErrNotReady", err)
	}
}

func TestWaitReadyMissingInstanceFailsFast(t *testing.T) {
	c, _ := newTest(t)
	if err := c.WaitReady(context.Background(), "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestFilesRoundTrip(t *testing.T) {
	c, srv := newTest(t)
	mustCreate(t, c, "proj1", true)
	ctx := context.Background()
	if err := c.PushFile(ctx, "proj1", "/etc/sandy/env", []byte("A=1\n"), FileMeta{Mode: 0o600}); err != nil {
		t.Fatal(err)
	}
	b, _ := srv.File("proj1", "/etc/sandy/env")
	if string(b) != "A=1\n" {
		t.Errorf("pushed = %q", b)
	}
	srv.PutFile("proj1", "/tmp/audit.txt", []byte("audit"))
	var buf bytes.Buffer
	if err := c.PullFile(ctx, "proj1", "/tmp/audit.txt", &buf); err != nil {
		t.Fatal(err)
	}
	if buf.String() != "audit" {
		t.Errorf("pulled = %q", buf.String())
	}
	if err := c.PullFile(ctx, "proj1", "/missing", io.Discard); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing file: err = %v, want ErrNotFound", err)
	}
}

func TestInjectedErrorsPropagate(t *testing.T) {
	c, srv := newTest(t)
	boom := errors.New("socket closed")
	srv.Err["GetInstancesFull"] = boom
	if _, err := c.List(context.Background(), true); !errors.Is(err, boom) {
		t.Errorf("err = %v, want wrapped injected error", err)
	}
}

func TestParseImageRef(t *testing.T) {
	src, err := ParseImageRef("images:ubuntu/26.04/cloud")
	if err != nil || src.Server != "https://images.linuxcontainers.org" || src.Protocol != "simplestreams" || src.Alias != "ubuntu/26.04/cloud" {
		t.Errorf("remote: %+v, %v", src, err)
	}
	if src.String() != "images:ubuntu/26.04/cloud" {
		t.Errorf("String() = %q", src.String())
	}
	if src, err := ParseImageRef("sandy-base"); err != nil || src.Server != "" || src.String() != "sandy-base" {
		t.Errorf("local: %+v, %v", src, err)
	}
	for _, bad := range []string{"", "nope:x", "images:"} {
		if _, err := ParseImageRef(bad); err == nil {
			t.Errorf("%q: want an error", bad)
		}
	}
}

func TestPublishAndAliases(t *testing.T) {
	c, srv := newTest(t)
	ctx := context.Background()
	mustCreate(t, c, "b1", false)
	mustCreate(t, c, "b2", true)

	fp, err := c.Publish(ctx, "b1", map[string]string{"sandy.image": "sandy-base"}, "sandy-base/20261205-1000")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.ImageAlias(ctx, "sandy-base"); !errors.Is(err, ErrNotFound) {
		t.Errorf("plain alias before SetAlias: %v", err)
	}
	if err := c.SetAlias(ctx, "sandy-base", fp, "d"); err != nil {
		t.Fatal(err)
	}
	if got, err := c.ImageAlias(ctx, "sandy-base"); err != nil || got != fp {
		t.Errorf("alias -> %q, %v", got, err)
	}
	img, ok := srv.Image("sandy-base/20261205-1000")
	if !ok || img.Properties["sandy.image"] != "sandy-base" {
		t.Errorf("dated alias image: %+v", img)
	}

	// Moving the alias to a second build.
	fp2, err := c.Publish(ctx, "b1", nil, "sandy-base/20261205-1100")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.SetAlias(ctx, "sandy-base", fp2, "d"); err != nil {
		t.Fatal(err)
	}
	if got, _ := c.ImageAlias(ctx, "sandy-base"); got != fp2 {
		t.Errorf("alias not moved: %q", got)
	}

	// A running instance can't be published.
	if _, err := c.Publish(ctx, "b2", nil); err == nil {
		t.Error("publishing a running instance: want an error")
	}
}

// TestExecSharedOutputBuffer: one buffer for stdout and stderr, written from
// two goroutines as the real client does. Fails under -race without the lock.
func TestExecSharedOutputBuffer(t *testing.T) {
	c, srv := newTest(t)
	mustCreate(t, c, "vm", true)
	srv.Exec = func(_ string, _ api.InstanceExecPost, args *incus.InstanceExecArgs) int {
		done := make(chan struct{})
		go func() {
			for range 100 {
				_, _ = io.Copy(args.Stderr, strings.NewReader("e"))
			}
			close(done)
		}()
		for range 100 {
			_, _ = io.Copy(args.Stdout, strings.NewReader("o"))
		}
		<-done
		return 0
	}
	var b bytes.Buffer
	if _, err := c.Exec(context.Background(), "vm", ExecSpec{Command: []string{"x"}, Stdout: &b, Stderr: &b}); err != nil {
		t.Fatal(err)
	}
	if b.Len() != 200 {
		t.Errorf("got %d bytes, want 200", b.Len())
	}
}
