package incusx

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"
)

// WindowSize is a terminal size in cells.
type WindowSize struct{ Width, Height int }

// ExecSpec describes one command run inside an instance.
//
// Env is sent over the Incus socket, never argv. M0 found it is still visible
// to Incus API clients (operation metadata, `incus monitor`); see ADR 0010.
type ExecSpec struct {
	Command []string
	Env     map[string]string
	User    uint32 // 0 = root
	Group   uint32
	Cwd     string

	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer // ignored when Interactive (the PTY merges it into Stdout)

	// Interactive allocates a PTY of the given initial size. Sizes received on
	// Resize are forwarded as window-resize control messages.
	Interactive bool
	Size        WindowSize
	Resize      <-chan WindowSize
}

// Exec runs a command and returns its exit code. A non-zero exit is not an
// error; err is only set if the command couldn't be run or ctx ended.
// Without a deadline on ctx, Exec waits as long as the command runs.
func (c *Client) Exec(ctx context.Context, name string, s ExecSpec) (int, error) {
	req := api.InstanceExecPost{
		Command:     s.Command,
		Environment: s.Env,
		User:        s.User,
		Group:       s.Group,
		Cwd:         s.Cwd,
		Interactive: s.Interactive,
		WaitForWS:   true,
	}
	if s.Interactive {
		req.Width, req.Height = s.Size.Width, s.Size.Height
	}

	done := make(chan struct{})
	defer close(done)
	// The client copies stdout and stderr in separate goroutines. Callers
	// often pass one buffer for both, and concurrent writes (or ReadFrom on
	// a bytes.Buffer) can corrupt or empty it, so writes are serialised.
	var mu sync.Mutex
	args := &incus.InstanceExecArgs{
		Stdin:    orEmpty(s.Stdin),
		Stdout:   lockedWriter{&mu, orDiscard(s.Stdout)},
		Stderr:   lockedWriter{&mu, orDiscard(s.Stderr)},
		DataDone: make(chan bool),
	}
	if s.Interactive && s.Resize != nil {
		args.Control = func(conn *websocket.Conn) { controlLoop(conn, s.Resize, done) }
	}

	what := fmt.Sprintf("exec %q in %s", s.Command, name)
	op, err := c.api.ExecInstance(name, req, args)
	if err := wait(ctx, what, op, err); err != nil {
		return -1, err
	}
	// The operation can finish before the output has drained.
	select {
	case <-args.DataDone:
	case <-ctx.Done():
		return -1, fmt.Errorf("%s: %w", what, ctx.Err())
	}
	if args.DataErr != nil {
		return -1, fmt.Errorf("%s: output: %w", what, args.DataErr)
	}
	return exitCode(op.Get().Metadata)
}

// lockedWriter serialises writes through a shared mutex. It also hides
// io.ReaderFrom, so io.Copy can't call ReadFrom on the target concurrently.
type lockedWriter struct {
	mu *sync.Mutex
	w  io.Writer
}

func (l lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

// jsonWriter is the part of *websocket.Conn the control loop needs.
type jsonWriter interface{ WriteJSON(v any) error }

// controlLoop forwards window sizes as Incus exec control messages until done.
func controlLoop(w jsonWriter, resize <-chan WindowSize, done <-chan struct{}) {
	for {
		select {
		case <-done:
			return
		case sz, ok := <-resize:
			if !ok {
				return
			}
			msg := api.InstanceExecControl{
				Command: "window-resize",
				Args: map[string]string{
					"width":  strconv.Itoa(sz.Width),
					"height": strconv.Itoa(sz.Height),
				},
			}
			if w.WriteJSON(msg) != nil {
				return // connection gone; the exec is ending
			}
		}
	}
}

func exitCode(meta map[string]any) (int, error) {
	switch v := meta["return"].(type) {
	case float64: // JSON numbers decode as float64
		return int(v), nil
	case int:
		return v, nil
	default:
		return -1, fmt.Errorf("exec: no exit code in operation metadata (%T)", meta["return"])
	}
}

// readyInterval is the pause between WaitReady attempts (a var for tests).
var readyInterval = 2 * time.Second

// ErrNotReady is returned by WaitReady when the guest agent never answered.
var ErrNotReady = errors.New("guest agent not ready")

// WaitReady polls until the guest's incus-agent runs a command, or ctx ends
// (default ReadyTimeout). Replaces v1's `until incus exec … true` loop.
func (c *Client) WaitReady(ctx context.Context, name string) error {
	ctx, cancel := withDefault(ctx, ReadyTimeout)
	defer cancel()
	var last error
	for {
		attempt, cancelAttempt := context.WithTimeout(ctx, 10*time.Second)
		code, err := c.Exec(attempt, name, ExecSpec{Command: []string{"true"}})
		cancelAttempt()
		if err == nil && code == 0 {
			return nil
		}
		if err == nil {
			err = fmt.Errorf("exit code %d", code)
		}
		if errors.Is(err, ErrNotFound) {
			return err
		}
		last = err
		select {
		case <-ctx.Done():
			if last == nil {
				return fmt.Errorf("%s: %w", name, ErrNotReady)
			}
			return fmt.Errorf("%s: %w: %w", name, ErrNotReady, last)
		case <-time.After(readyInterval):
		}
	}
}

func orEmpty(r io.Reader) io.Reader {
	if r == nil {
		return eofReader{}
	}
	return r
}

func orDiscard(w io.Writer) io.Writer {
	if w == nil {
		return io.Discard
	}
	return w
}

type eofReader struct{}

func (eofReader) Read([]byte) (int, error) { return 0, io.EOF }
