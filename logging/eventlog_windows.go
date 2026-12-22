//go:build windows

package logging

import (
	"errors"
	"fmt"

	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc/eventlog"

	"vbx-core/host"
)

// eventLogAppKey ist der Registrierungspfad der klassischen
// Anwendungsereignisquellen unter Windows.
const eventLogAppKey = `SYSTEM\CurrentControlSet\Services\EventLog\Application`

// eventSink schreibt in das Windows-Ereignisprotokoll.
type eventSink interface {
	Write(level host.Level, id uint32, msg string) error
	Close() error
}

type winEventSink struct {
	log *eventlog.Log
}

// openEventSink öffnet die gemeinsame, bei der Installation registrierte
// Ereignisquelle. Der Dienst selbst legt keine Quelle an.
func openEventSink() (eventSink, error) {
	l, err := eventlog.Open(EventSource)
	if err != nil {
		return nil, err
	}
	return &winEventSink{log: l}, nil
}

func (s *winEventSink) Write(level host.Level, id uint32, msg string) error {
	switch level {
	case host.LevelWarning:
		return s.log.Warning(id, msg)
	case host.LevelError, host.LevelCritical:
		return s.log.Error(id, msg)
	default:
		return s.log.Info(id, msg)
	}
}

func (s *winEventSink) Close() error { return s.log.Close() }

// EnsureEventSource registriert die gemeinsame Ereignisquelle VBX und richtet
// ihre Nachrichtendatei ein. Die Funktion benötigt Administratorrechte und wird
// nur vom Installationsmechanismus aufgerufen, nicht bei jedem Dienststart.
//
// Eine vorhandene Quelle wird aktualisiert, damit auch ältere Installationen
// die VBX-Event-IDs im Bereich 1100-1106 korrekt anzeigen.
func EnsureEventSource() error {
	msgPath, err := ensureMessageFile()
	if err != nil {
		return fmt.Errorf("Ereignis-Nachrichtendatei: %w", err)
	}

	keyPath := eventLogAppKey + `\` + EventSource
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, keyPath, registry.SET_VALUE|registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		if err := eventlog.Install(EventSource, msgPath, false, eventlog.Info|eventlog.Warning|eventlog.Error); err != nil {
			return fmt.Errorf("Ereignisquelle %q: %w", EventSource, err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("Ereignisquelle %q: %w", EventSource, err)
	}
	defer key.Close()

	if err := key.SetStringValue("EventMessageFile", msgPath); err != nil {
		return fmt.Errorf("Ereignisquelle %q: EventMessageFile: %w", EventSource, err)
	}
	if err := key.SetDWordValue("TypesSupported", uint32(eventlog.Info|eventlog.Warning|eventlog.Error)); err != nil {
		return fmt.Errorf("Ereignisquelle %q: TypesSupported: %w", EventSource, err)
	}
	if err := key.SetDWordValue("CustomSource", 1); err != nil {
		return fmt.Errorf("Ereignisquelle %q: CustomSource: %w", EventSource, err)
	}
	return nil
}

// RemoveEventSource entfernt die gemeinsame Ereignisquelle. Sie darf erst
// entfernt werden, wenn kein VBX-Dienst mehr installiert ist.
func RemoveEventSource() error {
	appKey, err := registry.OpenKey(registry.LOCAL_MACHINE, eventLogAppKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer appKey.Close()
	if err := registry.DeleteKey(appKey, EventSource); err != nil && err != registry.ErrNotExist {
		return err
	}
	return nil
}
