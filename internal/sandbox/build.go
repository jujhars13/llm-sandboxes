package sandbox

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/jujhars13/llm-sandboxes/internal/config"
	"github.com/jujhars13/llm-sandboxes/internal/env"
	"github.com/jujhars13/llm-sandboxes/internal/incusx"
)

// Image properties sandy sets on every build (ADR 0012), so `doctor` can
// tell when an image is stale or its cloud-init has changed.
const (
	PropImage     = "sandy.image"             // image name, e.g. sandy-default
	PropBuilt     = "sandy.built"             // RFC 3339 build time
	PropSource    = "sandy.source"            // base ref or parent alias
	PropParent    = "sandy.parent"            // fingerprint built from
	PropCloudInit = "sandy.cloud_init_sha256" // hash of the cloud-init file
)

// buildSize is used when config.yaml has no `default` size.
var buildSize = config.Size{CPU: 2, Memory: config.ByteSize{Raw: "4GiB"}, Disk: config.ByteSize{Bytes: 10 << 30, Raw: "10GiB"}}

// buildVMSize is the `default` size's CPU and memory with the smallest
// configured disk. A published image's root size is the build VM's disk
// size, and Incus refuses to create an instance with a smaller disk than its
// image, so building on the smallest disk keeps every size usable.
func buildVMSize(sizes map[string]config.Size) config.Size {
	size, ok := sizes["default"]
	if !ok {
		size = buildSize
	}
	for _, sz := range sizes {
		if sz.Disk.Raw != "" && (size.Disk.Raw == "" || sz.Disk.Bytes < size.Disk.Bytes) {
			size.Disk = sz.Disk
		}
	}
	return size
}

// BuildOptions control one build.
type BuildOptions struct {
	// KeepFailed leaves the build VM in place when the build fails, for
	// `incus exec`-ing in to debug. It is deleted on the next build.
	KeepFailed bool
}

// BuildResult describes a published image.
type BuildResult struct {
	Alias       string // the plain alias, now pointing at this build
	Dated       string // <image>/<YYYYMMDD-HHMM>
	Fingerprint string
	LogDir      string // cloud-init status and output from the build VM
}

// BuildVMName is the build VM's instance name for an image.
func BuildVMName(image string) string { return "sandy-build-" + image }

// Build builds one image layer with cloud-init and publishes it (ADR 0012):
// a build VM boots the parent (a remote base, or a local image for `from:`
// layers) with the image's cloud-init as user-data; when cloud-init has
// finished cleanly, cloud-init is disabled, the VM is stopped and published
// as <image>/<date>, and the plain alias is moved to it.
//
// A `from:` parent must already be built; rebuilding stale parents is M3.
func (m *Manager) Build(ctx context.Context, image string, o BuildOptions) (*BuildResult, error) {
	g := m.Config.Global
	img, ok := g.Images[image]
	if !ok {
		return nil, fmt.Errorf("unknown image %q (see images: in config.yaml)", image)
	}
	if !g.Network.BuildIP.IsValid() {
		return nil, errors.New("config.yaml: network.build_ip is required to build images")
	}
	name := BuildVMName(image)
	if len(name) > 63 {
		return nil, fmt.Errorf("image name %q is too long for a build VM name", image)
	}

	userData, err := os.ReadFile(m.Config.CloudInitPath(image))
	if err != nil {
		return nil, fmt.Errorf("images.%s.cloud_init: %w", image, err)
	}
	if !bytes.HasPrefix(userData, []byte("#cloud-config")) {
		return nil, fmt.Errorf("%s must start with #cloud-config", m.Config.CloudInitPath(image))
	}
	sum := sha256.Sum256(userData)

	var src incusx.ImageSource
	if img.Base != "" {
		if src, err = incusx.ParseImageRef(img.Base); err != nil {
			return nil, fmt.Errorf("images.%s.base: %w", image, err)
		}
	} else {
		src = incusx.ImageSource{Alias: img.From}
		if _, err := m.Incus.ImageAlias(ctx, img.From); errors.Is(err, incusx.ErrNotFound) {
			return nil, fmt.Errorf("%s is built from %s, which hasn't been built yet: run `sandy build %s` first", image, img.From, img.From)
		} else if err != nil {
			return nil, err
		}
	}

	if err := m.clearStaleBuildVM(ctx, name, image); err != nil {
		return nil, err
	}
	if m.Proxy != nil {
		if err := m.Proxy.Up(ctx); err != nil {
			return nil, fmt.Errorf("proxy: %w", err)
		}
	}

	started := m.now().UTC()
	res := &BuildResult{
		Alias:  image,
		Dated:  image + "/" + started.Format("20060102-1504"),
		LogDir: filepath.Join(m.StateDir, "builds", image, started.Format("20060102T150405Z")),
	}
	if _, err := m.Incus.ImageAlias(ctx, res.Dated); err == nil {
		return nil, fmt.Errorf("%s already exists; wait a minute and build again", res.Dated)
	}
	if err := os.MkdirAll(res.LogDir, 0o700); err != nil {
		return nil, err
	}

	pool, err := m.Incus.RootPool(ctx)
	if err != nil {
		return nil, err
	}
	spec := m.buildSpec(name, image, src, pool, string(userData))
	m.logf("building %s from %s in %s (%s)", image, src, name, g.Network.BuildIP)
	if err := m.Incus.Create(ctx, spec); err != nil {
		return nil, err
	}

	ok = false
	defer func() {
		if ok || !o.KeepFailed {
			m.deleteBuildVM(ctx, name)
		} else {
			m.logf("keeping %s for debugging (`incus exec %s -- bash`); the next build deletes it", name, name)
		}
	}()

	if err := m.startAndWait(ctx, name); err != nil {
		return nil, err
	}
	if img.From != "" {
		// The parent was published with cloud-init disabled. Re-arm it so
		// this layer's user-data runs as on a first boot, then reboot.
		m.logf("re-enabling cloud-init for this layer")
		if err := m.rootSh(ctx, name, rearmScript, nil); err != nil {
			return nil, err
		}
		if err := m.Incus.Stop(ctx, name, false); err != nil {
			return nil, err
		}
		if err := m.startAndWait(ctx, name); err != nil {
			return nil, err
		}
	}

	m.logf("waiting for cloud-init (logs: %s)", res.LogDir)
	if err := m.waitCloudInit(ctx, name, res.LogDir); err != nil {
		return nil, err
	}

	m.logf("checking the image hardening")
	var out bytes.Buffer
	if err := m.rootSh(ctx, name, hardeningCheck, &out); err != nil {
		return nil, fmt.Errorf("%s fails the ADR 0012 hardening checks:\n%s", image, strings.TrimSpace(out.String()))
	}

	m.logf("disabling cloud-init and cleaning up")
	if err := m.rootSh(ctx, name, finaliseScript, nil); err != nil {
		return nil, err
	}
	if err := m.Incus.Stop(ctx, name, false); err != nil {
		return nil, err
	}

	inst, err := m.Incus.Get(ctx, name)
	if err != nil {
		return nil, err
	}
	props := map[string]string{
		"description": fmt.Sprintf("%s built %s", image, started.Format(time.RFC3339)),
		PropImage:     image,
		PropBuilt:     started.Format(time.RFC3339),
		PropSource:    src.String(),
		PropParent:    inst.Config["volatile.base_image"],
		PropCloudInit: hex.EncodeToString(sum[:]),
	}
	m.logf("publishing %s", res.Dated)
	if res.Fingerprint, err = m.Incus.Publish(ctx, name, props, res.Dated); err != nil {
		return nil, err
	}
	if err := m.Incus.SetAlias(ctx, image, res.Fingerprint, "latest "+image+" build"); err != nil {
		return nil, err
	}
	ok = true
	m.logf("built %s -> %s (%.12s)", image, res.Dated, res.Fingerprint)
	return res, nil
}

// rearmScript makes a published image run cloud-init again for one layer
// build. A layer's user-data with no `users:` key would get cloud-init's
// default (`users: [default]`): an "ubuntu" user with sudo rights. The
// drop-in sets an empty list instead; a layer that sets users: still wins.
const rearmScript = `set -e
printf '# Written by sandy: never create the default user (ADR 0012).\nusers: []\n' > /etc/cloud/cloud.cfg.d/99-sandy-no-default-user.cfg
rm -f /etc/cloud/cloud-init.disabled
cloud-init clean --logs`

// hardeningCheck enforces ADR 0012's hardening on every layer before it is
// published, whatever its cloud-init did: cloud-init only reports a runcmd
// failure if the last command fails, so a refused purge can pass unnoticed.
// It prints one line per problem and exits 1 if there are any.
const hardeningCheck = `fail=0
problem() { echo "- $1"; fail=1; }
getent passwd ubuntu >/dev/null && problem "the default ubuntu user exists"
for b in sudo sudo-rs sshd; do command -v "$b" >/dev/null && problem "$b is installed ($(command -v "$b"))"; done
[ "$(id -u agent 2>/dev/null)" = 1000 ] || problem "user agent is missing or not uid 1000"
id -nG agent 2>/dev/null | grep -qwE 'sudo|admin|wheel|adm|lxd|incus' && problem "agent is in a privileged group ($(id -nG agent))"
[ "$(passwd -S root | cut -d' ' -f2)" = L ] || problem "root's password is not locked"
exit $fail`

// finaliseScript runs as root before publishing: cloud-init must not run
// again in sandboxes (it would create the default sudo user), each sandbox
// should get its own machine-id, and the build's logs (audit, journal,
// cloud-init) must not end up in every sandbox's audit trail.
const finaliseScript = `set -e
touch /etc/cloud/cloud-init.disabled
cloud-init clean --logs
apt-get clean
truncate -s 0 /etc/machine-id
rm -f /var/lib/dbus/machine-id
# Each sandbox's audit trail starts empty, without the build's events.
truncate -s 0 /var/log/audit/audit.log
rm -f /var/log/audit/audit.log.[0-9]*
journalctl --rotate >/dev/null 2>&1 && journalctl --vacuum-time=1s >/dev/null 2>&1 || true`

func (m *Manager) buildSpec(name, image string, src incusx.ImageSource, pool, userData string) incusx.Spec {
	g := m.Config.Global
	size := buildVMSize(g.Sizes)
	devices := incusx.Devices{
		"eth0": {"type": "nic", "network": g.Network.Bridge, "name": "eth0", "ipv4.address": g.Network.BuildIP.String()},
	}
	if size.Disk.Raw != "" {
		devices["root"] = map[string]string{"type": "disk", "path": "/", "pool": pool, "size": size.Disk.Raw}
	}
	cfg := map[string]string{
		incusx.KeyBuild:        image,
		incusx.KeyIP:           g.Network.BuildIP.String(),
		"cloud-init.user-data": userData,
	}
	if size.CPU > 0 {
		cfg["limits.cpu"] = strconv.Itoa(size.CPU)
	}
	if size.Memory.Raw != "" {
		cfg["limits.memory"] = size.Memory.Raw
	}
	return incusx.Spec{
		Name:          name,
		Image:         src.Alias,
		ImageServer:   src.Server,
		ImageProtocol: src.Protocol,
		Profiles:      []string{"default"},
		Config:        cfg,
		Devices:       devices,
	}
}

// clearStaleBuildVM deletes a build VM left by an earlier build of the same
// image. Anything else with that name is left alone.
func (m *Manager) clearStaleBuildVM(ctx context.Context, name, image string) error {
	inst, err := m.Incus.Get(ctx, name)
	if errors.Is(err, incusx.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if inst.Config[incusx.KeyManaged] != "true" || inst.Config[incusx.KeyBuild] != image {
		return fmt.Errorf("instance %s %w", name, ErrNotManaged)
	}
	m.logf("deleting %s left by an earlier build", name)
	return m.Incus.Delete(ctx, name)
}

func (m *Manager) deleteBuildVM(ctx context.Context, name string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cancel()
	if err := m.Incus.Delete(ctx, name); err != nil && !errors.Is(err, incusx.ErrNotFound) {
		m.logf("warning: deleting %s: %v (delete it by hand)", name, err)
	}
}

func (m *Manager) startAndWait(ctx context.Context, name string) error {
	if err := m.Incus.Start(ctx, name); err != nil {
		return err
	}
	return m.Incus.WaitReady(ctx, name)
}

// rootSh runs a shell script as root in the guest; a non-zero exit is an error.
func (m *Manager) rootSh(ctx context.Context, name, script string, stdout *bytes.Buffer) error {
	var stderr bytes.Buffer
	spec := incusx.ExecSpec{Command: []string{"sh", "-c", script}, Env: env.Base(true, ""), Stderr: &stderr}
	if stdout != nil {
		spec.Stdout = stdout
	}
	code, err := m.Incus.Exec(ctx, name, spec)
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("%s: %q exited %d: %s", name, firstLine(script), code, strings.TrimSpace(stderr.String()))
	}
	return nil
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}

// waitCloudInit waits for cloud-init to finish and saves its status and
// output log. Only a clean "done" (exit 0) passes: 1 is an error and 2 is
// "degraded" (recoverable errors, e.g. a failed runcmd), both fail the build.
func (m *Manager) waitCloudInit(ctx context.Context, name, logDir string) error {
	var status bytes.Buffer
	code, err := m.Incus.Exec(ctx, name, incusx.ExecSpec{
		Command: []string{"cloud-init", "status", "--wait", "--long"},
		Env:     env.Base(true, ""),
		Stdout:  &status,
		Stderr:  &status,
	})
	if err != nil {
		return fmt.Errorf("cloud-init status: %w", err)
	}
	_ = os.WriteFile(filepath.Join(logDir, "cloud-init-status.txt"), status.Bytes(), 0o600)
	for _, f := range []string{"/var/log/cloud-init-output.log", "/var/log/cloud-init.log"} {
		m.saveGuestFile(ctx, name, f, filepath.Join(logDir, filepath.Base(f)))
	}
	if code != 0 {
		what := map[int]string{1: "failed", 2: "finished with errors (degraded)"}[code]
		if what == "" {
			what = "exited " + strconv.Itoa(code)
		}
		return fmt.Errorf("cloud-init %s in %s; see %s:\n%s", what, name, logDir, strings.TrimSpace(status.String()))
	}
	return nil
}

func (m *Manager) saveGuestFile(ctx context.Context, name, guestPath, hostPath string) {
	f, err := os.OpenFile(hostPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600) //nolint:gosec // under sandy's state dir
	if err != nil {
		m.logf("warning: %v", err)
		return
	}
	defer func() { _ = f.Close() }()
	if err := m.Incus.PullFile(ctx, name, guestPath, f); err != nil {
		m.logf("warning: saving %s: %v", guestPath, err)
	}
}
