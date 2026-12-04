package main

import (
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"
)

const reclaimBatchBytes = 8 << 20

var releasedHeapBytes atomic.Int64

var memoryReclaimWake = sync.OnceValue(func() chan struct{} {
	wake := make(chan struct{}, 1)
	go func() {
		for range wake {
			if releasedHeapBytes.Load() < reclaimBatchBytes {
				continue
			}
			// Batch nearby releases and let the window detach old controls first.
			time.Sleep(350 * time.Millisecond)
			if releasedHeapBytes.Swap(0) >= reclaimBatchBytes {
				debug.FreeOSMemory()
			}
		}
	}()
	return wake
})

// Report released buffers after their readers and presenters have stopped.
// Small releases accumulate without starting a timer or waking the collector.
func reclaimReleasedMemory(bytes int) {
	if bytes <= 0 || releasedHeapBytes.Add(int64(bytes)) < reclaimBatchBytes {
		return
	}
	select {
	case memoryReclaimWake() <- struct{}{}:
	default:
	}
}
