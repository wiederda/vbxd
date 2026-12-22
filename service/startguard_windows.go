//go:build windows

package service

import "sync"

// startRecorder stellt sicher, dass pro Dienststartversuch genau einmal
// entweder ein Fehlstart gezählt oder der Zähler zurückgesetzt wird.
type startRecorder struct {
	mu      sync.Mutex
	settled bool
	guard   failGuardOps
	name    string
}

func newStartRecorder(guard failGuardOps, name string) *startRecorder {
	return &startRecorder{guard: guard, name: name}
}

func (r *startRecorder) success(log failGuardLogger) bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	if r.settled {
		r.mu.Unlock()
		return false
	}
	r.settled = true
	r.mu.Unlock()
	if r.guard != nil {
		r.guard.markStartSuccess(r.name, log)
	}
	return true
}

func (r *startRecorder) failure(log failGuardLogger) bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	if r.settled {
		r.mu.Unlock()
		return false
	}
	r.settled = true
	r.mu.Unlock()
	if r.guard != nil {
		r.guard.markStartFailure(r.name, log)
	}
	return true
}
