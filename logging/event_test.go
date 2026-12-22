package logging

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vbx-core/host"
)

// recordingSink merkt sich EventLog-Schreibvorgänge für Tests.
type recordingSink struct {
	levels []host.Level
	ids    []uint32
	writes []string
	err    error
	closed bool
}

func (s *recordingSink) Write(level host.Level, id uint32, msg string) error {
	if s.err != nil {
		return s.err
	}
	s.levels = append(s.levels, level)
	s.ids = append(s.ids, id)
	s.writes = append(s.writes, msg)
	return nil
}

func (s *recordingSink) Close() error {
	s.closed = true
	return nil
}

func TestEventIDsStable(t *testing.T) {
	cases := []struct {
		name string
		got  uint32
		want uint32
	}{
		{"ServiceStarted", EventServiceStarted, 1000},
		{"ServiceStopped", EventServiceStopped, 1001},
		{"ServiceStartFailed", EventServiceStartFailed, 1100},
		{"RuntimeFatalError", EventRuntimeFatalError, 1101},
		{"ApiStartFailed", EventAPIStartFailed, 1102},
		{"ApiKeyLoadFailed", EventAPIKeyLoadFailed, 1103},
		{"ServiceUnexpectedStop", EventServiceUnexpectedStop, 1104},
		{"ServiceStopFailed", EventServiceStopFailed, 1105},
		{"SecurityOperationFailed", EventSecurityOperationFailed, 1106},
		{"ServiceWarning", EventServiceWarning, 1200},
	}
	for _, c := range cases {
		if c.got != c.want {
			t.Errorf("%s: Event-ID %d, erwartet %d", c.name, c.got, c.want)
		}
	}
}

func TestFormatEventStructure(t *testing.T) {
	old := Version
	Version = "1.2.3"
	defer func() { Version = old }()

	l := &Logger{level: host.LevelInfo, service: "DemoDienst"}
	info := l.formatEvent(Event{
		ID:      EventServiceStarted,
		Name:    "ServiceStarted",
		Level:   host.LevelInfo,
		Message: "gestartet",
	})
	for _, want := range []string{
		"EventID=1000\n",
		"Event=ServiceStarted\n",
		"Service=DemoDienst\n",
		"Level=Information\n",
		"Version=1.2.3\n",
		"Message=gestartet",
	} {
		if !strings.Contains(info, want) {
			t.Errorf("Informationsereignis enthält %q nicht:\n%s", want, info)
		}
	}
	if strings.Contains(info, "Code=") {
		t.Errorf("Informationsereignis darf keinen Code enthalten:\n%s", info)
	}

	errEvent := l.formatEvent(Event{
		ID:      EventAPIStartFailed,
		Name:    "ApiStartFailed",
		Level:   host.LevelError,
		Message: "Port belegt\nZeile 2",
	})
	for _, want := range []string{
		"EventID=1102\n",
		"Event=ApiStartFailed\n",
		"Level=Error\n",
		"Code=1102",
	} {
		if !strings.Contains(errEvent, want) {
			t.Errorf("Fehlerereignis enthält %q nicht:\n%s", want, errEvent)
		}
	}
	if strings.Contains(errEvent, "\nZeile 2") {
		t.Errorf("Meldung wurde nicht bereinigt:\n%s", errEvent)
	}
}

func TestLogfDoesNotWriteEventLog(t *testing.T) {
	l, err := New(Options{Level: "debug"})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	sink := &recordingSink{}
	l.events = sink

	l.Infof("normale Meldung")
	if len(sink.writes) != 0 {
		t.Fatalf("normale Meldung wurde in das EventLog geschrieben: %v", sink.writes)
	}

	l.EventServiceStartFailed(errors.New("Port belegt"))
	if len(sink.writes) != 1 {
		t.Fatalf("EventLog-Eintrag fehlt: %v", sink.writes)
	}
	if sink.ids[0] != EventServiceStartFailed || sink.levels[0] != host.LevelError {
		t.Fatalf("falsche ID oder Stufe: id=%d level=%v", sink.ids[0], sink.levels[0])
	}
}

// TestEventDoesNotDuplicateInFileLog prüft die Kanaltrennung: Ein
// Ereignisprotokoll-Eintrag erscheint nicht zusätzlich als Zeile im Datei-Log.
// Die Detailausgabe erfolgt dort ausdrücklich über Logf.
func TestEventDoesNotDuplicateInFileLog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "event.log")
	l, err := New(Options{Level: "debug", File: path})
	if err != nil {
		t.Fatal(err)
	}
	l.events = &recordingSink{}

	l.EventServiceStartFailed(errors.New("Port belegt"))
	l.Infof("Detail: Startfehler")
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if strings.Contains(text, "konnte nicht gestartet werden") {
		t.Errorf("Ereignis wurde doppelt in die Logdatei geschrieben:\n%s", text)
	}
	if !strings.Contains(text, "Detail: Startfehler") {
		t.Errorf("Detailmeldung fehlt im Datei-Log:\n%s", text)
	}
}

// TestOnlyErrorsReachEventLog stellt sicher, dass Erfolgs- und Warnmeldungen
// nicht im Anwendungsprotokoll erscheinen.
func TestOnlyErrorsReachEventLog(t *testing.T) {
	l := &Logger{level: host.LevelInfo, service: "DemoDienst"}
	sink := &recordingSink{}
	l.events = sink

	l.Event(Event{ID: EventServiceStarted, Name: "ServiceStarted", Level: host.LevelInfo, Message: "gestartet"})
	l.Event(Event{ID: EventServiceStopped, Name: "ServiceStopped", Level: host.LevelInfo, Message: "beendet"})
	l.Event(Event{ID: EventServiceWarning, Name: "ServiceWarning", Level: host.LevelWarning, Message: "warnung"})
	if len(sink.writes) != 0 {
		t.Fatalf("Nicht-Fehler wurden ins EventLog geschrieben: %v", sink.writes)
	}

	l.EventServiceStopFailed(errors.New("OnStop fehlgeschlagen"))
	if len(sink.writes) != 1 || sink.ids[0] != EventServiceStopFailed || sink.levels[0] != host.LevelError {
		t.Fatalf("Fehlerereignis fehlt oder ist falsch: ids=%v levels=%v", sink.ids, sink.levels)
	}
}

func TestEventWriteFailureDisablesSink(t *testing.T) {
	l := &Logger{level: host.LevelInfo, service: "DemoDienst"}
	sink := &recordingSink{err: errors.New("Quelle fehlt")}
	l.events = sink

	l.EventServiceStartFailed(errors.New("Startfehler"))
	if l.events != nil {
		t.Fatal("fehlerhafte EventLog-Senke wurde nicht deaktiviert")
	}
	if !sink.closed {
		t.Fatal("fehlerhafte EventLog-Senke wurde nicht geschlossen")
	}

	// Weitere Ereignisse dürfen keinen neuen Schreibversuch auslösen.
	l.EventServiceStopFailed(errors.New("Stoppfehler"))
	if len(sink.writes) != 0 {
		t.Fatalf("nach dem Fehler wurde erneut geschrieben: %v", sink.writes)
	}
}
