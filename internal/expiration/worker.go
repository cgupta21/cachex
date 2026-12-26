package expiration

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// Sweeper removes up to limit expired keys and returns how many were removed.
type Sweeper interface {
	PurgeExpired(limit int) int
}

// Worker periodically runs bounded expiration sweeps and integrates with
// server.Lifecycle as a managed Component.
type Worker struct {
	sweeper   Sweeper
	interval  time.Duration
	batchSize int
	logger    *slog.Logger

	mu      sync.Mutex
	running bool
	stopCh  chan struct{}
	wg      sync.WaitGroup
}

// NewWorker creates a background expiration Worker.
func NewWorker(sweeper Sweeper, interval time.Duration, batchSize int, logger *slog.Logger) *Worker {
	if sweeper == nil {
		panic("expiration.NewWorker: sweeper must not be nil")
	}
	if interval <= 0 {
		interval = 100 * time.Millisecond
	}
	if batchSize <= 0 {
		batchSize = 64
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Worker{
		sweeper:   sweeper,
		interval:  interval,
		batchSize: batchSize,
		logger:    logger,
	}
}

// Name implements server.Component.
func (w *Worker) Name() string {
	return "expiration-worker"
}

// Start launches the background expiration ticker loop.
func (w *Worker) Start(_ context.Context) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.running {
		return nil
	}
	w.stopCh = make(chan struct{})
	w.running = true
	w.wg.Add(1)
	go w.loop(w.stopCh)
	w.logger.Info("expiration worker started", "interval", w.interval.String(), "batch_size", w.batchSize)
	return nil
}

// Stop signals the background loop to exit and waits until it completes or ctx
// expires.
func (w *Worker) Stop(ctx context.Context) error {
	w.mu.Lock()
	if !w.running {
		w.mu.Unlock()
		return nil
	}
	stopCh := w.stopCh
	w.running = false
	close(stopCh)
	w.mu.Unlock()

	done := make(chan struct{})
	go func() {
		w.wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		w.logger.Info("expiration worker stopped cleanly")
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (w *Worker) loop(stopCh <-chan struct{}) {
	defer w.wg.Done()
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()

	for {
		select {
		case <-stopCh:
			return
		case <-ticker.C:
			if removed := w.sweeper.PurgeExpired(w.batchSize); removed > 0 {
				w.logger.Debug("background expiration sweep removed keys", "count", removed)
			}
		}
	}
}
