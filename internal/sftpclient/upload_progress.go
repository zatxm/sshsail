package sftpclient

import "math/bits"

// UploadPercent includes a verified resume offset already counted in BytesDone.
// Reserve 100 for a successful commit, including an empty file or directory.
func (t *TransferSnapshot) UploadPercent() (int, bool) {
	if t.Operation != OperationUpload {
		return 0, false
	}
	return t.Percent()
}

// Percent works for uploads and downloads. Unknown totals have no percentage.
func (t *TransferSnapshot) Percent() (int, bool) {
	if t.State == TransferCompleted {
		return 100, true
	}
	if t.BytesTotal <= 0 {
		return 0, false
	}
	if t.BytesDone >= t.BytesTotal {
		return 99, true
	}
	hi, lo := bits.Mul64(uint64(max(t.BytesDone, 0)), 100)
	n, _ := bits.Div64(hi, lo, uint64(t.BytesTotal))
	return int(n), true
}

// PanelUpload returns a running upload first, then the next queued upload,
// otherwise the most recently queued upload. No history slice is copied.
func (w *Worker) PanelUpload() (TransferSnapshot, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	var queued, latest *TransferSnapshot
	for i := range w.transfers {
		t := &w.transfers[i].snapshot
		if t.Operation != OperationUpload {
			continue
		}
		if t.State == TransferRunning {
			return *t, true
		}
		if t.State == TransferQueued && (queued == nil || t.QueueOrder < queued.QueueOrder) {
			queued = t
		}
		if latest == nil || t.QueueOrder > latest.QueueOrder {
			latest = t
		}
	}
	if queued != nil {
		return *queued, true
	}
	if latest != nil {
		return *latest, true
	}
	return TransferSnapshot{}, false
}
