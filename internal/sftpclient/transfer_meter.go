package sftpclient

import "time"

func (w *Worker) setTotals(id uint64, files int, bytes int64) {
	w.mu.Lock()
	j := w.byID[id]
	if j == nil || (j.snapshot.FilesTotal == files && j.snapshot.BytesTotal == bytes) {
		w.mu.Unlock()
		return
	}
	j.snapshot.FilesTotal, j.snapshot.BytesTotal = files, bytes
	w.mu.Unlock()
	w.changed()
}

func (w *Worker) setSourceModTime(id uint64, mod time.Time) {
	w.mu.Lock()
	if j := w.byID[id]; j != nil {
		j.snapshot.SourceModTime = mod
	}
	w.mu.Unlock()
}

func (w *Worker) setProgress(id uint64, files int, bytes, resumed int64) {
	w.mu.Lock()
	j := w.byID[id]
	if j == nil || j.snapshot.State.ended() {
		w.mu.Unlock()
		return
	}
	s := &j.snapshot
	if files == s.FilesDone && bytes == s.BytesDone && resumed == s.Resumed {
		w.mu.Unlock()
		return
	}
	now := w.clock()
	flush := files != s.FilesDone || (s.BytesTotal > 0 && bytes >= s.BytesTotal)
	s.FilesDone, s.BytesDone, s.Resumed = files, bytes, resumed
	if interval := now.Sub(j.rateAt); interval >= rateWindow && s.State == TransferRunning {
		sample := float64(max(int64(0), bytes-j.rateBytes)) / interval.Seconds()
		if j.rate != 0 {
			sample = j.rate*0.6 + sample*0.4
		}
		j.rate, j.rateAt, j.rateBytes = sample, now, bytes
		s.BytesPerSecond = int64(sample)
	}
	// Keep exact byte counts above, but coalesce repaint requests across files.
	flush = flush || w.progressAt.IsZero() || now.Sub(w.progressAt) >= progressFrameInterval
	if flush {
		w.progressAt = now
	}
	w.mu.Unlock()
	if flush {
		w.changed()
	}
}
