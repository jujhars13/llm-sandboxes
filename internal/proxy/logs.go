package proxy

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os/exec"
	"strings"

	"github.com/jujhars13/llm-sandboxes/assets"
)

// LogOptions select proxy log lines.
type LogOptions struct {
	Follow bool
	Since  string // passed to `docker logs --since` (e.g. 10m, 2026-12-05T10:00:00)
	Raw    bool   // print smokescreen's JSON lines as they are
}

// Streamer runs a command, writing its stdout and stderr to w until it
// exits or ctx ends. Replaceable in tests.
type Streamer func(ctx context.Context, w io.Writer, name string, args ...string) error

func streamCommand(ctx context.Context, w io.Writer, name string, args ...string) error {
	if _, err := exec.LookPath(name); err != nil {
		return fmt.Errorf("%s not found: proxy logs need Docker", name)
	}
	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // fixed binary (docker), sandy's own args
	cmd.Stdout, cmd.Stderr = w, w                  // same writer: exec serialises the writes
	return cmd.Run()
}

// Logs writes the proxy decisions for requests from ip to w. smokescreen
// has one log for every sandbox until per-VM roles exist (M4), so lines are
// picked by source address.
func (p *Proxy) Logs(ctx context.Context, w io.Writer, ip string, o LogOptions) error {
	st, err := p.Status(ctx)
	if err != nil {
		return err
	}
	if st == NotCreated {
		return fmt.Errorf("%s doesn't exist, so there are no proxy logs", assets.ProxyContainer)
	}
	args := []string{"container", "logs"}
	if o.Follow {
		args = append(args, "--follow")
	}
	if o.Since != "" {
		args = append(args, "--since", o.Since)
	}
	args = append(args, assets.ProxyContainer)

	stream := p.Stream
	if stream == nil {
		stream = streamCommand
	}
	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() { done <- FilterLog(pr, w, ip, o.Raw) }()
	err = stream(ctx, pw, "docker", args...)
	_ = pw.Close()
	ferr := <-done
	if ctx.Err() != nil { // interrupted while following: not an error
		return nil
	}
	return errors.Join(err, ferr)
}

// decision is the part of a smokescreen CANONICAL-PROXY-DECISION line sandy shows.
type decision struct {
	Msg     string `json:"msg"`
	Time    string `json:"time"`
	Allow   bool   `json:"allow"`
	Type    string `json:"proxy_type"`
	Host    string `json:"requested_host"`
	Reason  string `json:"decision_reason"`
	Status  int    `json:"status_code"`
	Remote  string `json:"inbound_remote_addr"`
	Message string `json:"error"`
}

// FilterLog copies the decision lines from r whose source address is ip to
// w, formatted one per line (or raw). Other lines are dropped.
func FilterLog(r io.Reader, w io.Writer, ip string, raw bool) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		line := sc.Bytes()
		var d decision
		if json.Unmarshal(line, &d) != nil || d.Msg != "CANONICAL-PROXY-DECISION" {
			continue
		}
		host, _, err := net.SplitHostPort(d.Remote)
		if err != nil || host != ip {
			continue
		}
		if raw {
			_, err = fmt.Fprintf(w, "%s\n", line)
		} else {
			_, err = fmt.Fprintln(w, formatDecision(d))
		}
		if err != nil {
			return err
		}
	}
	return sc.Err()
}

func formatDecision(d decision) string {
	verdict := "DENY "
	if d.Allow {
		verdict = "ALLOW"
	}
	out := fmt.Sprintf("%s  %s  %-7s %s", d.Time, verdict, strings.ToUpper(d.Type), d.Host)
	if !d.Allow && d.Reason != "" {
		out += "  (" + d.Reason + ")"
	}
	if d.Message != "" {
		out += "  error: " + d.Message
	}
	return out
}
