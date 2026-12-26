package main

import (
	"bytes"
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"cachex/internal/config"
	"cachex/internal/engine"
	"cachex/internal/protocol"
	"cachex/internal/server"
	"cachex/internal/storage"
)

func TestSplitArgs(t *testing.T) {
	tests := []struct {
		name    string
		line    string
		want    []string
		wantErr bool
	}{
		{name: "simple", line: "SET foo bar", want: []string{"SET", "foo", "bar"}},
		{name: "double quotes", line: `SET msg "hello world"`, want: []string{"SET", "msg", "hello world"}},
		{name: "single quotes", line: `SET msg 'single quoted'`, want: []string{"SET", "msg", "single quoted"}},
		{name: "escapes", line: `SET bin "a\nb\tc\x00\\"`, want: []string{"SET", "bin", "a\nb\tc\x00\\"}},
		{name: "empty quoted", line: `SET empty ""`, want: []string{"SET", "empty", ""}},
		{name: "unterminated quote", line: `SET k "oops`, wantErr: true},
		{name: "trailing backslash", line: `SET k \`, wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := splitArgs(tc.line)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for %q, got %v", tc.line, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error for %q: %v", tc.line, err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("splitArgs(%q):\n got: %q\nwant: %q", tc.line, got, tc.want)
			}
		})
	}
}

func TestFormatValue(t *testing.T) {
	if got := formatValue(protocol.SimpleString("OK")); got != "OK" {
		t.Fatalf("unexpected simple string: %q", got)
	}
	if got := formatValue(protocol.ErrorValue("ERR bad")); got != "(error) ERR bad" {
		t.Fatalf("unexpected error: %q", got)
	}
	if got := formatValue(protocol.Integer(42)); got != "(integer) 42" {
		t.Fatalf("unexpected integer: %q", got)
	}
	if got := formatValue(protocol.NullBulkString()); got != "(nil)" {
		t.Fatalf("unexpected null: %q", got)
	}
	if got := formatValue(protocol.BulkString([]byte("hi"))); got != `"hi"` {
		t.Fatalf("unexpected bulk string: %q", got)
	}
	if got := formatValue(protocol.Array([]protocol.Value{protocol.BulkString([]byte("a")), protocol.NullBulkString()})); got != "1) \"a\"\n2) (nil)" {
		t.Fatalf("unexpected array: %q", got)
	}
}

func TestCLISingleAndInteractive(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Port = 0
	cfg.LogLevel = "error"
	logger, _ := config.NewLogger(cfg, &bytes.Buffer{})
	srv := server.NewTCPServer(cfg, logger, engine.NewEngine(storage.NewMemoryStore()))
	if err := srv.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = srv.Stop(context.Background()) }()

	limits := protocol.DefaultLimits()
	val, err := executeOnce(srv.Addr(), []string{"SET", "greeting", "hello world"}, limits, 2*time.Second)
	if err != nil || val.Str != "OK" {
		t.Fatalf("executeOnce SET failed: val=%+v err=%v", val, err)
	}

	var out bytes.Buffer
	var errOut bytes.Buffer
	input := strings.NewReader("GET greeting\nINCR num\nquit\n")
	if err := runInteractive(srv.Addr(), limits, 2*time.Second, input, &out, &errOut); err != nil {
		t.Fatalf("runInteractive failed: %v", err)
	}

	got := out.String()
	if !strings.Contains(got, `"hello world"`) || !strings.Contains(got, "(integer) 1") {
		t.Fatalf("unexpected interactive output: %q", got)
	}
}
