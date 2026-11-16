package analytics

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"
)

// Sink persists a batch of clicks (Postgres COPY in production, a slice in tests).
type Sink interface {
	InsertClicks(ctx context.Context, clicks []Click) error
}

// Recorder takes clicks off the redirect hot path: Record never blocks, a background worker
// batches into the database every FlushEvery or BatchSize clicks. If the buffer is full (the DB
// is down or slow) clicks are dropped and counted. Losing a few analytics rows beats making
// every redirect wait on the database.
type Recorder struct {
	ch         chan Click
	sink       Sink
	batchSize  int
	flushEvery time.Duration
	dropped    atomic.Int64
	recorded   atomic.Int64
	wg         sync.WaitGroup
	mu         sync.RWMutex // guards closed: a send on a closed channel would panic
	closed     bool
}

func NewRecorder(sink Sink, buffer, batchSize int, flushEvery time.Duration) *Recorder {
	r := &Recorder{ch: make(chan Click, buffer), sink: sink, batchSize: batchSize, flushEvery: flushEvery}
	r.wg.Add(1)
	go r.run()
	return r
}

func (r *Recorder) Record(c Click) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.closed {
		r.dropped.Add(1)
		return
	}
	select {
	case r.ch <- c:
	default:
		r.dropped.Add(1)
	}
}

func (r *Recorder) Stats() (recorded, dropped int64) { return r.recorded.Load(), r.dropped.Load() }

func (r *Recorder) run() {
	defer r.wg.Done()
	t := time.NewTicker(r.flushEvery)
	defer t.Stop()
	batch := make([]Click, 0, r.batchSize)
	flush := func() {
		if len(batch) == 0 {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := r.sink.InsertClicks(ctx, batch); err != nil {
			slog.Error("flushing clicks failed", "n", len(batch), "err", err)
			r.dropped.Add(int64(len(batch)))
		} else {
			r.recorded.Add(int64(len(batch)))
		}
		batch = batch[:0]
	}
	for {
		select {
		case c, ok := <-r.ch:
			if !ok {
				flush()
				return
			}
			batch = append(batch, c)
			if len(batch) >= r.batchSize {
				flush()
			}
		case <-t.C:
			flush()
		}
	}
}

// Close stops accepting clicks and flushes what's buffered (called on graceful shutdown).
func (r *Recorder) Close() {
	r.mu.Lock()
	if !r.closed {
		r.closed = true
		close(r.ch)
	}
	r.mu.Unlock()
	r.wg.Wait()
}
