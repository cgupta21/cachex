package server

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	"cachex/internal/config"
)

type stubComponent struct {
	name     string
	startFn  func(ctx context.Context) error
	stopFn   func(ctx context.Context) error
	eventsMu *sync.Mutex
	events   *[]string
}

func (s *stubComponent) Name() string {
	return s.name
}

func (s *stubComponent) record(action string) {
	if s.eventsMu == nil || s.events == nil {
		return
	}
	s.eventsMu.Lock()
	*s.events = append(*s.events, action+":"+s.name)
	s.eventsMu.Unlock()
}

func (s *stubComponent) Start(ctx context.Context) error {
	s.record("start")
	if s.startFn != nil {
		return s.startFn(ctx)
	}
	return nil
}

func (s *stubComponent) Stop(ctx context.Context) error {
	s.record("stop")
	if s.stopFn != nil {
		return s.stopFn(ctx)
	}
	return nil
}

func testConfig(timeout time.Duration) config.Config {
	cfg := config.DefaultConfig()
	cfg.ShutdownTimeout = config.Duration{Duration: timeout}
	return cfg
}

func TestLifecycleStartAndShutdownOrder(t *testing.T) {
	var mu sync.Mutex
	var events []string

	a := &stubComponent{name: "alpha", eventsMu: &mu, events: &events}
	b := &stubComponent{name: "beta", eventsMu: &mu, events: &events}
	c := &stubComponent{name: "gamma", eventsMu: &mu, events: &events}

	cfg := testConfig(2 * time.Second)
	logger, err := config.NewLogger(cfg, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("NewLogger: %v", err)
	}

	lc := NewLifecycle(cfg, logger, a, b, c)
	if lc.State() != StateIdle {
		t.Fatalf("expected initial state %q, got %q", StateIdle, lc.State())
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- lc.Run(ctx)
	}()

	deadline := time.Now().Add(time.Second)
	for lc.State() != StateRunning && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if lc.State() != StateRunning {
		cancel()
		t.Fatalf("expected lifecycle to reach %q, got %q", StateRunning, lc.State())
	}

	cancel()

	if err := <-done; err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if lc.State() != StateStopped {
		t.Fatalf("expected final state %q, got %q", StateStopped, lc.State())
	}

	want := []string{
		"start:alpha",
		"start:beta",
		"start:gamma",
		"stop:gamma",
		"stop:beta",
		"stop:alpha",
	}
	if !reflect.DeepEqual(events, want) {
		t.Fatalf("unexpected lifecycle order:\n got: %v\nwant: %v", events, want)
	}
}

func TestLifecycleRollbackOnStartFailure(t *testing.T) {
	var mu sync.Mutex
	var events []string
	boom := errors.New("start failed")

	a := &stubComponent{name: "alpha", eventsMu: &mu, events: &events}
	b := &stubComponent{name: "beta", eventsMu: &mu, events: &events}
	c := &stubComponent{
		name:     "gamma",
		eventsMu: &mu,
		events:   &events,
		startFn: func(context.Context) error {
			return boom
		},
	}

	cfg := testConfig(2 * time.Second)
	logger, _ := config.NewLogger(cfg, &bytes.Buffer{})
	lc := NewLifecycle(cfg, logger, a, b, c)

	err := lc.Start(context.Background())
	if !errors.Is(err, boom) {
		t.Fatalf("expected start error wrapping %v, got %v", boom, err)
	}
	if lc.State() != StateStopped {
		t.Fatalf("expected state %q after rollback, got %q", StateStopped, lc.State())
	}

	want := []string{
		"start:alpha",
		"start:beta",
		"start:gamma",
		"stop:beta",
		"stop:alpha",
	}
	if !reflect.DeepEqual(events, want) {
		t.Fatalf("unexpected rollback order:\n got: %v\nwant: %v", events, want)
	}
}

func TestLifecycleShutdownRespectsTimeout(t *testing.T) {
	hanging := &stubComponent{
		name: "hanging",
		stopFn: func(ctx context.Context) error {
			<-ctx.Done()
			return ctx.Err()
		},
	}

	cfg := testConfig(50 * time.Millisecond)
	logger, _ := config.NewLogger(cfg, &bytes.Buffer{})
	lc := NewLifecycle(cfg, logger, hanging)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- lc.Run(ctx)
	}()

	deadline := time.Now().Add(time.Second)
	for lc.State() != StateRunning && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()

	err := <-done
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded on hanging shutdown, got %v", err)
	}
	if lc.State() != StateStopped {
		t.Fatalf("expected final state %q, got %q", StateStopped, lc.State())
	}
}

func TestLifecycleRejectsDoubleStartAndAllowsNoopShutdown(t *testing.T) {
	cfg := testConfig(time.Second)
	logger, _ := config.NewLogger(cfg, &bytes.Buffer{})
	lc := NewLifecycle(cfg, logger)

	if err := lc.Shutdown(context.Background()); err != nil {
		t.Fatalf("expected idle Shutdown to be a no-op, got %v", err)
	}
	if err := lc.Start(context.Background()); err == nil {
		t.Fatal("expected Start after Shutdown to return error")
	}

	lc2 := NewLifecycle(cfg, logger)
	if err := lc2.Start(context.Background()); err != nil {
		t.Fatalf("unexpected Start error: %v", err)
	}
	if err := lc2.Start(context.Background()); err == nil {
		t.Fatal("expected second Start to return error")
	}
	if err := lc2.Shutdown(context.Background()); err != nil {
		t.Fatalf("unexpected Shutdown error: %v", err)
	}
	if err := lc2.Shutdown(context.Background()); err != nil {
		t.Fatalf("expected repeated Shutdown to be a no-op, got %v", err)
	}
}
