package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	"cachex/internal/config"
)

// State describes the current lifecycle phase of a Server.
type State string

const (
	StateIdle     State = "idle"
	StateStarting State = "starting"
	StateRunning  State = "running"
	StateStopping State = "stopping"
	StateStopped  State = "stopped"
)

// Component represents a managed subsystem that participates in server startup
// and graceful shutdown.
type Component interface {
	Name() string
	Start(ctx context.Context) error
	Stop(ctx context.Context) error
}

// Lifecycle coordinates ordered startup and reverse-order graceful shutdown of
// registered components.
type Lifecycle struct {
	cfg        config.Config
	logger     *slog.Logger
	components []Component

	mu      sync.Mutex
	state   State
	started []Component
}

// NewLifecycle creates a Lifecycle for the given configuration, logger, and
// optional components. If logger is nil, slog.Default() is used.
func NewLifecycle(cfg config.Config, logger *slog.Logger, components ...Component) *Lifecycle {
	if logger == nil {
		logger = slog.Default()
	}

	copied := make([]Component, 0, len(components))
	for _, c := range components {
		if c != nil {
			copied = append(copied, c)
		}
	}

	return &Lifecycle{
		cfg:        cfg,
		logger:     logger,
		components: copied,
		state:      StateIdle,
	}
}

// State returns the current lifecycle state.
func (l *Lifecycle) State() State {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.state
}

// Start initializes all registered components in registration order.
// If any component fails to start, previously started components are stopped
// in reverse order before returning the error.
func (l *Lifecycle) Start(ctx context.Context) error {
	l.mu.Lock()
	if l.state != StateIdle {
		current := l.state
		l.mu.Unlock()
		return fmt.Errorf("cannot start lifecycle from state %q", current)
	}
	l.state = StateStarting
	l.started = nil
	l.mu.Unlock()

	l.logger.Info(
		"starting cachex server lifecycle",
		"address", l.cfg.Address(),
		"log_level", l.cfg.LogLevel,
		"log_format", l.cfg.LogFormat,
		"shutdown_timeout", l.cfg.ShutdownTimeout.Duration.String(),
		"components", len(l.components),
	)

	var started []Component
	for _, comp := range l.components {
		l.logger.Debug("starting component", "component", comp.Name())
		if err := comp.Start(ctx); err != nil {
			startErr := fmt.Errorf("start component %q: %w", comp.Name(), err)
			rollbackCtx, cancel := context.WithTimeout(context.Background(), l.cfg.ShutdownTimeout.Duration)
			rollbackErr := l.stopComponents(rollbackCtx, started)
			cancel()

			l.mu.Lock()
			l.started = nil
			l.state = StateStopped
			l.mu.Unlock()

			return errors.Join(startErr, rollbackErr)
		}
		started = append(started, comp)
	}

	l.mu.Lock()
	l.started = started
	l.state = StateRunning
	l.mu.Unlock()

	l.logger.Info("cachex server lifecycle running", "address", l.cfg.Address())
	return nil
}

// Shutdown stops all started components in reverse order using the provided
// context deadline. Calling Shutdown on an idle or already stopped lifecycle
// is a safe no-op.
func (l *Lifecycle) Shutdown(ctx context.Context) error {
	l.mu.Lock()
	switch l.state {
	case StateIdle:
		l.state = StateStopped
		l.mu.Unlock()
		return nil
	case StateStopped:
		l.mu.Unlock()
		return nil
	case StateStopping:
		l.mu.Unlock()
		return errors.New("shutdown already in progress")
	}
	l.state = StateStopping
	toStop := make([]Component, len(l.started))
	copy(toStop, l.started)
	l.started = nil
	l.mu.Unlock()

	l.logger.Info("shutting down cachex server lifecycle", "components", len(toStop))
	err := l.stopComponents(ctx, toStop)

	l.mu.Lock()
	l.state = StateStopped
	l.mu.Unlock()

	if err != nil {
		l.logger.Error("cachex server lifecycle stopped with errors", "error", err)
		return err
	}

	l.logger.Info("cachex server lifecycle stopped cleanly")
	return nil
}

// Run starts the lifecycle, blocks until ctx is canceled, and performs a
// graceful shutdown bounded by cfg.ShutdownTimeout.
func (l *Lifecycle) Run(ctx context.Context) error {
	if err := l.Start(ctx); err != nil {
		return err
	}

	<-ctx.Done()

	shutdownCtx, cancel := context.WithTimeout(context.Background(), l.cfg.ShutdownTimeout.Duration)
	defer cancel()

	return l.Shutdown(shutdownCtx)
}

func (l *Lifecycle) stopComponents(ctx context.Context, comps []Component) error {
	var errs []error
	for i := len(comps) - 1; i >= 0; i-- {
		comp := comps[i]
		l.logger.Debug("stopping component", "component", comp.Name())
		if err := comp.Stop(ctx); err != nil {
			errs = append(errs, fmt.Errorf("stop component %q: %w", comp.Name(), err))
		}
	}
	return errors.Join(errs...)
}
