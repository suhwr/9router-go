package chat

import (
	"sync"
	"sync/atomic"
	"time"

	"9router/proxy/internal/db"
	"9router/proxy/internal/log"
)

const (
	usageWriteQueueDepth  = 4096
	usageBundleQueueDepth = 16384
	usageBundleBatchMax   = 512
	usageDropLogInterval  = int64(5 * time.Second)
)

type usageWriteJob func()

type usageBundleTask struct {
	repo    *db.Repo
	handler *ChatHandler
	build   func() (db.UsageBundleWrite, bool)
	daily   *dailyUsageDelta
	flushCh chan struct{}
}

var (
	usageWriteOnce     sync.Once
	usageWriteQueue    chan usageWriteJob
	usageBundleOnce    sync.Once
	usageBundleQueue   chan usageBundleTask
	usageWritesDropped atomic.Int64
	usageDropLogLast   atomic.Int64
	// usageSynchronous runs every job inline at enqueue time. The integration
	// harness sets it: its assertions read usage rows straight after the HTTP
	// response, and teaching every one of them to drain would hide the exact
	// ordering the production path guarantees anyway.
	usageSynchronous atomic.Bool
)

func logUsageDropRateLimited(dropped int64) {
	now := time.Now().UnixNano()
	last := usageDropLogLast.Load()
	if now-last >= usageDropLogInterval && usageDropLogLast.CompareAndSwap(last, now) {
		log.Warn("usage", "write queue full, dropping usage row", "dropped_total", dropped)
	}
}

func ensureUsageWorker() {
	usageWriteOnce.Do(func() {
		usageWriteQueue = make(chan usageWriteJob, usageWriteQueueDepth)
		go func() {
			for job := range usageWriteQueue {
				job()
			}
		}()
	})
}

func ensureUsageBundleWorker() {
	usageBundleOnce.Do(func() {
		usageBundleQueue = make(chan usageBundleTask, usageBundleQueueDepth)
		go runUsageBundleWorker(usageBundleQueue)
	})
}

func runUsageBundleWorker(ch <-chan usageBundleTask) {
	batch := make([]usageBundleTask, 0, usageBundleBatchMax)
	for first := range ch {
		batch = batch[:0]
		var flushCh chan struct{}
		if first.flushCh != nil {
			flushCh = first.flushCh
		} else {
			batch = append(batch, first)
			for len(batch) < usageBundleBatchMax {
				select {
				case next := <-ch:
					if next.flushCh != nil {
						flushCh = next.flushCh
						goto drainDone
					}
					batch = append(batch, next)
				default:
					goto drainDone
				}
			}
		}
	drainDone:
		if len(batch) > 0 {
			flushUsageBundleBatch(batch)
		}
		if flushCh != nil {
			close(flushCh)
		}
	}
}

func flushUsageBundleBatch(tasks []usageBundleTask) {
	// Fast path: all tasks share the same repo/handler (production always has 1).
	i := 0
	for i < len(tasks) {
		repo := tasks[i].repo
		handler := tasks[i].handler
		bundles := make([]db.UsageBundleWrite, 0, len(tasks)-i)
		dailies := make([]dailyUsageDelta, 0, len(tasks)-i)
		for i < len(tasks) && tasks[i].repo == repo && tasks[i].handler == handler {
			if tasks[i].build != nil {
				if b, ok := tasks[i].build(); ok {
					bundles = append(bundles, b)
				}
			}
			if tasks[i].daily != nil {
				dailies = append(dailies, *tasks[i].daily)
			}
			i++
		}
		if repo != nil && len(bundles) > 0 {
			if err := repo.WriteUsageBundles(bundles); err != nil {
				log.Error("usage", "insert batch failed", "count", len(bundles), "error", err)
			}
		}
		if handler != nil && len(dailies) > 0 {
			handler.upsertDailyUsageBatch(dailies)
		}
	}
}

func enqueueUsageBundle(task usageBundleTask) {
	if usageSynchronous.Load() {
		flushUsageBundleBatch([]usageBundleTask{task})
		return
	}
	ensureUsageBundleWorker()
	select {
	case usageBundleQueue <- task:
	default:
		dropped := usageWritesDropped.Add(1)
		logUsageDropRateLimited(dropped)
	}
}

func enqueueUsageWrite(job usageWriteJob) {
	if job == nil {
		return
	}
	if usageSynchronous.Load() {
		job()
		return
	}
	ensureUsageWorker()
	select {
	case usageWriteQueue <- job:
	default:
		dropped := usageWritesDropped.Add(1)
		logUsageDropRateLimited(dropped)
	}
}

// FlushUsageWrites waits until every usage write enqueued before the call has
// landed, or the timeout expires. It is the drain hook for graceful shutdown
// and for tests that opt into the asynchronous path. Reports whether the
// drain completed.
func FlushUsageWrites(timeout time.Duration) bool {
	if usageSynchronous.Load() {
		return true
	}
	deadline := time.Now().Add(timeout)
	if usageBundleQueue != nil {
		rem := time.Until(deadline)
		if rem <= 0 {
			return false
		}
		done := make(chan struct{})
		select {
		case usageBundleQueue <- usageBundleTask{flushCh: done}:
		case <-time.After(rem):
			return false
		}
		rem = time.Until(deadline)
		if rem <= 0 {
			return false
		}
		select {
		case <-done:
		case <-time.After(rem):
			return false
		}
	}
	// A gateway that never served a request has no worker and nothing to drain.
	if usageWriteQueue == nil {
		return true
	}
	rem := time.Until(deadline)
	if rem <= 0 {
		return false
	}
	done := make(chan struct{})
	select {
	case usageWriteQueue <- func() { close(done) }:
	case <-time.After(rem):
		return false
	}
	rem = time.Until(deadline)
	if rem <= 0 {
		return false
	}
	select {
	case <-done:
		return true
	case <-time.After(rem):
		return false
	}
}

// SetUsageWritesSynchronousForTest toggles inline execution. The integration
// harness turns it on at boot; the async-specific tests turn it off and flush
// explicitly.
func SetUsageWritesSynchronousForTest(sync bool) {
	usageSynchronous.Store(sync)
}

// UsageWritesDropped reports how many usage jobs were discarded because the
// queue was full since process start.
func UsageWritesDropped() int64 {
	return usageWritesDropped.Load()
}
