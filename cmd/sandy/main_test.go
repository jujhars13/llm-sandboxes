package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/alecthomas/kong"
)

func parse(t *testing.T, args ...string) (*kong.Context, *bytes.Buffer) {
	t.Helper()
	var out bytes.Buffer
	var cli CLI
	parser, err := newParser(&cli, kong.Writers(&out, &out), kong.Exit(func(int) { t.Fatal("unexpected exit") }))
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := parser.Parse(args)
	if err != nil {
		t.Fatal(err)
	}
	return ctx, &out
}

func TestVersion(t *testing.T) {
	ctx, out := parse(t, "version")
	if err := ctx.Run(); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out.String(), "sandy dev") {
		t.Fatalf("unexpected output %q", out.String())
	}
}

func TestStubsReportNotImplemented(t *testing.T) {
	ctx, _ := parse(t, "up", "proj1")
	if err := ctx.Run(); !errors.Is(err, errNotImplemented) {
		t.Fatalf("got %v, want errNotImplemented", err)
	}
}
