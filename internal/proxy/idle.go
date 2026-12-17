package proxy

import (
	"io"
	"sync"
	"time"
)

// idleReader closes the underlying body when no byte arrives within idle.
// Closing the reader stops the timer. A timeout surfaces as errReadIdle so
// callers can classify it as truncation rather than a client cancel.
type idleReader struct {
	rc   io.ReadCloser
	idle time.Duration

	mu     sync.Mutex
	timer  *time.Timer
	closed bool
	timed  bool
}

func newIdleReader(rc io.ReadCloser, idle time.Duration) *idleReader {
	ir := &idleReader{rc: rc, idle: idle}
	if idle > 0 {
		ir.timer = time.AfterFunc(idle, ir.onIdle)
	}
	return ir
}

func (r *idleReader) onIdle() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	r.timed = true
	r.closed = true
	_ = r.rc.Close()
}

func (r *idleReader) reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.timer == nil {
		return
	}
	r.timer.Reset(r.idle)
}

func (r *idleReader) Read(p []byte) (int, error) {
	n, err := r.rc.Read(p)
	if n > 0 {
		r.reset()
	}
	r.mu.Lock()
	timed := r.timed
	r.mu.Unlock()
	if timed {
		return n, errReadIdle
	}
	return n, err
}

func (r *idleReader) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.timer != nil {
		r.timer.Stop()
	}
	if r.closed {
		return nil
	}
	r.closed = true
	return r.rc.Close()
}
