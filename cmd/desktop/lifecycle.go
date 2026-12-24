package main

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/yourusername/sg-playbook-reviewer/internal/reviewer"
)

// lifecycleController manages clean server shutdown with a grace window so page reloads (F5 / Ctrl+R)
// do not prematurely terminate the desktop backend.
type lifecycleController struct {
	mu          sync.Mutex
	gracePeriod time.Duration
	timer       *time.Timer
	shutdownCh  chan struct{}
	lastPing    atomic.Int64
}

func newLifecycleController(gracePeriod time.Duration) *lifecycleController {
	if gracePeriod <= 0 {
		gracePeriod = 2500 * time.Millisecond
	}
	lc := &lifecycleController{
		gracePeriod: gracePeriod,
		shutdownCh:  make(chan struct{}, 1),
	}
	lc.lastPing.Store(time.Now().Unix())
	return lc
}

// Touch records client activity and cancels any pending reload/close shutdown timer.
func (lc *lifecycleController) Touch() {
	lc.lastPing.Store(time.Now().Unix())
	lc.mu.Lock()
	if lc.timer != nil {
		lc.timer.Stop()
		lc.timer = nil
	}
	lc.mu.Unlock()
}

// ScheduleShutdown starts (or resets) a grace timer before signalling shutdown.
// If the browser reloads and calls GET / or /api/ping within the grace window, Touch() cancels shutdown.
func (lc *lifecycleController) ScheduleShutdown() {
	lc.mu.Lock()
	defer lc.mu.Unlock()
	if lc.timer != nil {
		lc.timer.Stop()
	}
	lc.timer = time.AfterFunc(lc.gracePeriod, func() {
		select {
		case lc.shutdownCh <- struct{}{}:
		default:
		}
	})
}

func (lc *lifecycleController) LastPingAge() time.Duration {
	return time.Since(time.Unix(lc.lastPing.Load(), 0))
}

func (lc *lifecycleController) Done() <-chan struct{} {
	return lc.shutdownCh
}

// progressStore stores live Pass 1 / Pass 2 progress for in-flight reviews keyed by review_id.
type progressStore struct {
	mu    sync.RWMutex
	items map[string]reviewer.ReviewProgress
}

func newProgressStore() *progressStore {
	return &progressStore{
		items: make(map[string]reviewer.ReviewProgress),
	}
}

func (ps *progressStore) Set(id string, p reviewer.ReviewProgress) {
	if id == "" {
		return
	}
	ps.mu.Lock()
	ps.items[id] = p
	ps.mu.Unlock()
}

func (ps *progressStore) Get(id string) reviewer.ReviewProgress {
	if id == "" {
		return reviewer.ReviewProgress{Stage: "idle"}
	}
	ps.mu.RLock()
	p, ok := ps.items[id]
	ps.mu.RUnlock()
	if !ok {
		return reviewer.ReviewProgress{Stage: "idle"}
	}
	return p
}

func (ps *progressStore) DeleteLater(id string, delay time.Duration) {
	if id == "" {
		return
	}
	time.AfterFunc(delay, func() {
		ps.mu.Lock()
		delete(ps.items, id)
		ps.mu.Unlock()
	})
}
