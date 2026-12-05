// Package term handles the host terminal for interactive execs: raw mode,
// the current size, and SIGWINCH as a stream of sizes.
package term

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	xterm "golang.org/x/term"

	"github.com/jujhars13/llm-sandboxes/internal/incusx"
)

// IsTerminal reports whether f is a terminal.
func IsTerminal(f *os.File) bool { return xterm.IsTerminal(int(f.Fd())) } //nolint:gosec // fd fits in int

// Size returns f's size, or 80x24 if it can't be read.
func Size(f *os.File) incusx.WindowSize {
	w, h, err := xterm.GetSize(int(f.Fd())) //nolint:gosec // fd fits in int
	if err != nil || w <= 0 || h <= 0 {
		return incusx.WindowSize{Width: 80, Height: 24}
	}
	return incusx.WindowSize{Width: w, Height: h}
}

// MakeRaw puts f into raw mode and returns a function that restores it.
func MakeRaw(f *os.File) (restore func(), err error) {
	fd := int(f.Fd()) //nolint:gosec // fd fits in int
	st, err := xterm.MakeRaw(fd)
	if err != nil {
		return nil, err
	}
	return func() { _ = xterm.Restore(fd, st) }, nil
}

// WatchResize sends f's size each time the terminal is resized, until ctx
// ends. The channel is closed then.
func WatchResize(ctx context.Context, f *os.File) <-chan incusx.WindowSize {
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGWINCH)
	out := make(chan incusx.WindowSize, 1)
	go func() {
		defer close(out)
		defer signal.Stop(sig)
		for {
			select {
			case <-ctx.Done():
				return
			case <-sig:
				sz := Size(f)
				select { // replace a queued, now stale, size
				case <-out:
				default:
				}
				out <- sz
			}
		}
	}()
	return out
}
