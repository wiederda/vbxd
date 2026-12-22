//go:build !windows

package logging

import (
	"errors"

	"vbx-core/host"
)

// eventSink ist die plattformneutrale Schnittstelle zum Ereignisprotokoll.
type eventSink interface {
	Write(level host.Level, id uint32, msg string) error
	Close() error
}

func openEventSink() (eventSink, error) {
	return nil, errors.New("Ereignisprotokoll wird auf dieser Plattform nicht unterstützt")
}

// EnsureEventSource ist unter Nicht-Windows-Plattformen nicht erforderlich.
func EnsureEventSource() error { return nil }

// RemoveEventSource ist unter Nicht-Windows-Plattformen nicht erforderlich.
func RemoveEventSource() error { return nil }
