// Package logging stellt die zentrale Protokollierung von VBXD bereit.
//
// Reguläre Meldungen gehen ausschließlich in die konfigurierte Logdatei.
// Optional rotiert die Datei nach Größe oder täglich; archivierte Dateien
// tragen die Endung .log.bak. Unter Windows erhält zusätzlich das
// Windows-Ereignisprotokoll die festgelegten Fehlerereignisse. Die Kanäle sind
// unabhängig von der Betriebssystemintegration; die Runtime kann auch ohne
// Dienst protokollieren.
package logging

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"vbx-core/host"
	"vbxd/configsize"
)

// EventSource ist die gemeinsame Windows-Ereignisquelle aller VBX-Dienste.
const EventSource = "VBX"

// Version ist die Version der laufenden VBX-Runtime für EventLog-Einträge.
// Sie wird von cmd/vbxd gesetzt.
var Version = "dev"

// SetVersion setzt die Runtime-Version für EventLog-Einträge.
func SetVersion(v string) {
	if strings.TrimSpace(v) != "" {
		Version = strings.TrimSpace(v)
	}
}

// Feste Event-IDs. Die IDs sind dauerhaft stabil und dürfen nicht für andere
// Bedeutungen wiederverwendet werden.
//
// In das Windows-Anwendungsprotokoll gelangen ausschließlich Fehler. Die IDs
// 1000, 1001 und 1200 sind für die früher geschriebenen Erfolgs- und
// Warnmeldungen reserviert und werden nicht mehr ausgegeben: Den
// Dienstlebenszyklus protokolliert bereits der Service Control Manager im
// Systemprotokoll, und Warnungen gehören in das Datei-Log.
const (
	EventServiceStarted          uint32 = 1000 // reserviert, wird nicht geschrieben
	EventServiceStopped          uint32 = 1001 // reserviert, wird nicht geschrieben
	EventServiceStartFailed      uint32 = 1100
	EventRuntimeFatalError       uint32 = 1101
	EventAPIStartFailed          uint32 = 1102
	EventAPIKeyLoadFailed        uint32 = 1103
	EventServiceUnexpectedStop   uint32 = 1104
	EventServiceStopFailed       uint32 = 1105
	EventSecurityOperationFailed uint32 = 1106
	EventServiceWarning          uint32 = 1200 // reserviert, wird nicht geschrieben
)

// Event beschreibt einen EventLog-Eintrag. Nur Fehlerereignisse werden auf
// diesem Weg protokolliert; normale Meldungen laufen über Logf.
type Event struct {
	ID      uint32
	Name    string
	Level   host.Level
	Message string
}

// Rotationsverfahren der Logdatei.
const (
	rotationNone  = ""
	rotationSize  = "size"
	rotationDaily = "daily"

	// defaultMaxFiles gilt, wenn eine Rotation aktiv ist und max_files fehlt.
	defaultMaxFiles = 5

	// dateLayout ist der Tagesschlüssel für die tägliche Rotation.
	dateLayout = "2006-01-02"
	// archiveStamp ist der Zeitstempel im Namen archivierter Dateien.
	archiveStamp = "20060102_150405"
	// archiveSuffix kennzeichnet archivierte Logdateien.
	archiveSuffix = ".log.bak"
)

// dailyPoll begrenzt den Warteabstand der täglichen Rotationsprüfung. Der
// eigentliche Rotationszeitpunkt bleibt lokale Mitternacht; die kurzen
// Warteabschnitte sorgen dafür, dass Zeitkorrekturen wirksam werden. Tests
// verkürzen den Wert.
var dailyPoll = time.Minute

// Rotation konfiguriert die Rotation der Logdatei. Es ist immer höchstens ein
// Verfahren aktiv; Type ist leer, "size" oder "daily".
type Rotation struct {
	Type        string `json:"type,omitempty"`
	MaxFileSize int64  `json:"max_file_size,omitempty"`
	MaxFiles    int    `json:"max_files,omitempty"`
}

// UnmarshalJSON akzeptiert max_file_size sowohl als numerischen Byte-Wert als
// auch als Zeichenkette mit natürlicher Größenangabe (z. B. "10MiB").
func (r *Rotation) UnmarshalJSON(data []byte) error {
	var raw struct {
		Type        string          `json:"type,omitempty"`
		MaxFileSize json.RawMessage `json:"max_file_size"`
		MaxFiles    int             `json:"max_files,omitempty"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*r = Rotation{Type: raw.Type, MaxFiles: raw.MaxFiles}
	if len(raw.MaxFileSize) == 0 {
		return nil
	}
	size, err := configsize.ParseJSON(raw.MaxFileSize)
	if err != nil {
		return fmt.Errorf("log.rotation.max_file_size: %w", err)
	}
	r.MaxFileSize = size
	return nil
}

// normalizedType liefert das Rotationsverfahren in Kleinschreibung.
func (r Rotation) normalizedType() string {
	return strings.ToLower(strings.TrimSpace(r.Type))
}

// Validate prüft die Rotationskonfiguration. Ohne Type wird nicht rotiert;
// Größen- und Tagesrotation lassen sich nicht kombinieren.
func (r Rotation) Validate() error {
	switch r.normalizedType() {
	case rotationNone:
		if r.MaxFileSize != 0 || r.MaxFiles != 0 {
			return errors.New("max_file_size und max_files erfordern type \"size\" oder \"daily\"")
		}
		return nil
	case rotationSize:
		if r.MaxFileSize <= 0 {
			return errors.New("max_file_size muss bei type \"size\" größer als 0 sein")
		}
		if r.MaxFiles < 0 {
			return errors.New("max_files darf nicht negativ sein")
		}
		return nil
	case rotationDaily:
		if r.MaxFileSize != 0 {
			return errors.New("max_file_size ist nur bei type \"size\" zulässig; size und daily werden nicht kombiniert")
		}
		if r.MaxFiles < 0 {
			return errors.New("max_files darf nicht negativ sein")
		}
		return nil
	default:
		return fmt.Errorf("unbekanntes Rotationsverfahren %q (erwartet: size oder daily)", r.Type)
	}
}

// Options konfiguriert die Protokollierung.
type Options struct {
	Level    string   // debug, info, warning, error, critical
	File     string   // Pfad der Logdatei (leer = keine Datei)
	Service  string   // Dienstname für EventLog-Einträge
	Rotation Rotation // optionales Rotationsverfahren

	// now ist eine Testhilfe. Ist sie nil, gilt time.Now.
	now func() time.Time
}

// ParseLevel wandelt einen Text in einen Schweregrad.
func ParseLevel(s string) (host.Level, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "info":
		return host.LevelInfo, nil
	case "debug":
		return host.LevelDebug, nil
	case "warning", "warn":
		return host.LevelWarning, nil
	case "error":
		return host.LevelError, nil
	case "critical", "fatal":
		return host.LevelCritical, nil
	default:
		return host.LevelInfo, fmt.Errorf("unbekannter Log-Level %q (erwartet: debug, info, warning, error, critical)", s)
	}
}

// Logger schreibt protokollierte Zeilen in die Logdatei und – unter Windows –
// in das Ereignisprotokoll.
type Logger struct {
	mu      sync.Mutex
	level   host.Level
	service string
	file    *rotatingFile
	events  eventSink
	closed  bool

	// rotationError merkt sich die zuletzt gemeldete Rotationsstörung, damit
	// ein dauerhaft fehlschlagender Vorgang keine Log-Endlosschleife erzeugt.
	rotationError string

	stopDaily chan struct{}
	dailyDone chan struct{}
}

// New öffnet die konfigurierten Kanäle.
func New(opts Options) (*Logger, error) {
	level, err := ParseLevel(opts.Level)
	if err != nil {
		return nil, err
	}
	l := &Logger{level: level, service: strings.TrimSpace(opts.Service)}
	if strings.TrimSpace(opts.File) != "" {
		rf, err := newRotatingFile(opts.File, opts.Rotation, opts.now)
		if err != nil {
			l.Close()
			return nil, fmt.Errorf("Logdatei %q: %w", opts.File, err)
		}
		l.file = rf
	}
	if runtime.GOOS == "windows" {
		sink, err := openEventSink()
		if err != nil {
			// Das Ereignisprotokoll ist optional: ohne registrierte Quelle
			// läuft die Protokollierung über die Logdatei weiter.
			l.Logf(host.LevelWarning, "Windows-Ereignisprotokoll nicht verfügbar: %v", err)
		} else {
			l.events = sink
		}
	}
	if l.file != nil && l.file.rotation == rotationDaily {
		l.stopDaily = make(chan struct{})
		l.dailyDone = make(chan struct{})
		go l.dailyLoop()
	}
	return l, nil
}

// Logf schreibt eine normale Meldung in die Logdatei. EventLog-Einträge
// entstehen ausschließlich über die Event-Methoden; so bleibt das EventLog auf
// wichtige Betriebsereignisse beschränkt.
func (l *Logger) Logf(level host.Level, format string, args ...any) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return
	}
	l.writeLocked(level, fmt.Sprintf(format, args...))
}

// writeLocked schreibt eine Zeile in die Logdatei. Der Aufrufer hält l.mu.
func (l *Logger) writeLocked(level host.Level, msg string) {
	if level < l.level || l.file == nil {
		return
	}
	l.writeFileLocked(level, msg)
}

// Lifecyclef schreibt Dienstereignisse unabhängig vom eingestellten Log-Level
// in die Datei. Die Meldungen bleiben auf Informationsstufe.
func (l *Logger) Lifecyclef(format string, args ...any) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed || l.file == nil {
		return
	}
	l.writeFileLocked(host.LevelInfo, fmt.Sprintf(format, args...))
}

func (l *Logger) writeFileLocked(level host.Level, msg string) {
	line := fmt.Sprintf("%s [%s] %s\n", time.Now().Format(time.RFC3339), level, msg)
	if _, err := l.file.Write([]byte(line)); err != nil {
		l.reportRotationErrorLocked(err)
	}
}

// reportRotationErrorLocked protokolliert eine Störung bei Rotation,
// Umbenennung oder Bereinigung direkt in die aktive Logdatei. Die Meldung
// wiederholt sich erst wieder nach einer erfolgreichen Rotation oder bei einer
// anderen Ursache; dadurch entsteht keine Endlosschleife.
func (l *Logger) reportRotationErrorLocked(err error) {
	if l.file == nil || err == nil {
		return
	}
	msg := err.Error()
	if msg == l.rotationError {
		return
	}
	l.rotationError = msg
	line := fmt.Sprintf("%s [%s] Logrotation fehlgeschlagen: %s\n",
		time.Now().Format(time.RFC3339), host.LevelError, msg)
	_ = l.file.writeRaw([]byte(line))
}

// dailyLoop prüft den Tageswechsel und rotiert auch ohne neue Logeinträge.
func (l *Logger) dailyLoop() {
	defer close(l.dailyDone)
	for {
		now := l.file.now()
		wait := nextMidnight(now).Sub(now)
		if wait > dailyPoll {
			wait = dailyPoll
		}
		if wait <= 0 {
			wait = time.Millisecond
		}
		timer := time.NewTimer(wait)
		select {
		case <-timer.C:
			l.rotateDaily()
		case <-l.stopDaily:
			timer.Stop()
			return
		}
	}
}

// rotateDaily rotiert die Logdatei, sobald der lokale Kalendertag gewechselt
// hat. Schlägt die Rotation fehl, bleibt die aktive Datei weiter nutzbar.
func (l *Logger) rotateDaily() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed || l.file == nil {
		return
	}
	now := l.file.now()
	if now.Format(dateLayout) == l.file.day {
		return
	}
	if l.file.size == 0 {
		// Eine leere Datei enthält nichts zu archivieren. Der Tageswechsel
		// wird dennoch vermerkt, damit die Rotation nur einmal geprüft wird.
		l.file.day = now.Format(dateLayout)
		return
	}
	if err := l.file.rotate(now); err != nil {
		l.reportRotationErrorLocked(err)
		return
	}
	l.rotationError = ""
}

// Event schreibt ein Fehlerereignis in das Windows-Ereignisprotokoll.
//
// Erfolgreiche Start- und Beendigungsmeldungen sowie Warnungen sind dort nicht
// vorgesehen; sie gehören in die Logdatei und laufen ausschließlich über Logf.
// Die eingestellte Log-Stufe beeinflusst das Ereignisprotokoll nicht. Damit
// Fehler bei fehlendem Ereignisprotokoll nicht verloren gehen, protokolliert
// der Aufrufer die Einzelheiten zusätzlich über Logf.
func (l *Logger) Event(ev Event) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return
	}
	if l.events == nil || !eventLogLevel(ev.Level) {
		return
	}
	if err := l.events.Write(ev.Level, ev.ID, l.formatEvent(ev)); err != nil {
		// Ein fehlgeschlagener EventLog-Schreibvorgang darf den Dienst nicht
		// beeinträchtigen. Er wird einmal im normalen Log vermerkt; danach
		// wird die Senke geschlossen, damit keine Fehlerschleife entsteht.
		l.writeLocked(host.LevelWarning, fmt.Sprintf("Windows-Ereignisprotokoll: %v", err))
		_ = l.events.Close()
		l.events = nil
	}
}

// eventLogLevel meldet, ob eine Stufe in das Windows-Anwendungsprotokoll
// gehört. Nur Fehler sind dort vorgesehen.
func eventLogLevel(level host.Level) bool {
	return level == host.LevelError || level == host.LevelCritical
}

func (l *Logger) formatEvent(ev Event) string {
	service := l.service
	if service == "" {
		service = "vbxd"
	}
	version := strings.TrimSpace(Version)
	if version == "" {
		version = "dev"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "EventID=%d\nEvent=%s\nService=%s\nLevel=%s\nVersion=%s\nMessage=%s",
		ev.ID, ev.Name, service, levelName(ev.Level), version, sanitizeEventText(ev.Message))
	if ev.Level == host.LevelError || ev.Level == host.LevelCritical {
		fmt.Fprintf(&b, "\nCode=%d", ev.ID)
	}
	return b.String()
}

func levelName(level host.Level) string {
	switch level {
	case host.LevelWarning:
		return "Warning"
	case host.LevelError, host.LevelCritical:
		return "Error"
	default:
		return "Information"
	}
}

// sanitizeEventText entfernt Zeilenumbrüche und begrenzt die Länge, damit der
// key=value-Aufbau nicht durch mehrzeilige Fehlertexte zerstört wird.
func sanitizeEventText(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.TrimSpace(s)
	const max = 500
	if len(s) > max {
		s = s[:max] + "..."
	}
	return s
}

// EventServiceStartFailed meldet einen fehlgeschlagenen Dienststart. Pro
// fehlgeschlagenem Start entsteht genau ein Eintrag; die Ursache steht in der
// Meldung.
func (l *Logger) EventServiceStartFailed(cause error) {
	l.Event(Event{ID: EventServiceStartFailed, Name: "ServiceStartFailed", Level: host.LevelError,
		Message: fmt.Sprintf("VBX-Dienst '%s' konnte nicht gestartet werden. Ursache: %s", l.serviceName(), errText(cause))})
}

// EventRuntimeFatalError meldet einen schwerwiegenden Laufzeitfehler.
func (l *Logger) EventRuntimeFatalError(cause error) {
	l.Event(Event{ID: EventRuntimeFatalError, Name: "RuntimeFatalError", Level: host.LevelError,
		Message: fmt.Sprintf("VBX-Dienst '%s': schwerwiegender Laufzeitfehler. Ursache: %s", l.serviceName(), errText(cause))})
}

// EventAPIStartFailed meldet einen fehlgeschlagenen API-Start im laufenden
// Betrieb. Beim Dienststart übernimmt EventServiceStartFailed diese Meldung.
func (l *Logger) EventAPIStartFailed(cause error) {
	l.Event(Event{ID: EventAPIStartFailed, Name: "ApiStartFailed", Level: host.LevelError,
		Message: fmt.Sprintf("VBX-Dienst '%s': API-Server konnte nicht gestartet werden. Ursache: %s", l.serviceName(), errText(cause))})
}

// EventAPIKeyLoadFailed meldet einen nicht ladbaren API-Schlüssel.
func (l *Logger) EventAPIKeyLoadFailed(cause error) {
	l.Event(Event{ID: EventAPIKeyLoadFailed, Name: "ApiKeyLoadFailed", Level: host.LevelError,
		Message: fmt.Sprintf("VBX-Dienst '%s': API-Schlüssel konnte nicht geladen werden. Ursache: %s", l.serviceName(), errText(cause))})
}

// EventServiceUnexpectedStop meldet ein unerwartetes Dienstende.
func (l *Logger) EventServiceUnexpectedStop(cause error) {
	l.Event(Event{ID: EventServiceUnexpectedStop, Name: "ServiceUnexpectedStop", Level: host.LevelError,
		Message: fmt.Sprintf("VBX-Dienst '%s' wurde unerwartet beendet. Ursache: %s", l.serviceName(), errText(cause))})
}

// EventServiceStopFailed meldet ein Dienstende mit Fehlern.
func (l *Logger) EventServiceStopFailed(cause error) {
	l.Event(Event{ID: EventServiceStopFailed, Name: "ServiceStopFailed", Level: host.LevelError,
		Message: fmt.Sprintf("VBX-Dienst '%s' wurde mit Fehlern beendet. Ursache: %s", l.serviceName(), errText(cause))})
}

// EventSecurityOperationFailed meldet einen Fehler bei einer
// sicherheitsrelevanten Operation, etwa beim Fehlstartschutz.
func (l *Logger) EventSecurityOperationFailed(cause error) {
	l.Event(Event{ID: EventSecurityOperationFailed, Name: "SecurityOperationFailed", Level: host.LevelError,
		Message: fmt.Sprintf("VBX-Dienst '%s': sicherheitsrelevante Operation fehlgeschlagen. Ursache: %s", l.serviceName(), errText(cause))})
}

func (l *Logger) serviceName() string {
	if l != nil && strings.TrimSpace(l.service) != "" {
		return l.service
	}
	return "vbxd"
}

func errText(err error) string {
	if err == nil {
		return "unbekannter Fehler"
	}
	return sanitizeEventText(err.Error())
}

func (l *Logger) Debugf(format string, args ...any) { l.Logf(host.LevelDebug, format, args...) }
func (l *Logger) Infof(format string, args ...any)  { l.Logf(host.LevelInfo, format, args...) }
func (l *Logger) Warnf(format string, args ...any)  { l.Logf(host.LevelWarning, format, args...) }
func (l *Logger) Errorf(format string, args ...any) { l.Logf(host.LevelError, format, args...) }
func (l *Logger) Criticalf(format string, args ...any) {
	l.Logf(host.LevelCritical, format, args...)
}

// Writer liefert einen io.Writer, der Zeilen als Info protokolliert. VBXD
// leitet die Programmausgabe (Print/Println) dorthin um, weil reguläre
// Meldungen ausschließlich in der Logdatei erscheinen.
func (l *Logger) Writer() io.Writer {
	return &lineWriter{log: l}
}

// Close schließt Datei und Ereignisprotokoll und beendet die tägliche Rotation.
func (l *Logger) Close() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return nil
	}
	l.closed = true
	if l.stopDaily != nil {
		close(l.stopDaily)
	}
	l.mu.Unlock()

	if l.dailyDone != nil {
		<-l.dailyDone
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	var first error
	if l.file != nil {
		if err := l.file.Close(); err != nil {
			first = err
		}
		l.file = nil
	}
	if l.events != nil {
		if err := l.events.Close(); err != nil && first == nil {
			first = err
		}
		l.events = nil
	}
	return first
}

// lineWriter puffert bis zum Zeilenende und protokolliert dann eine Zeile.
type lineWriter struct {
	log *Logger
	mu  sync.Mutex
	buf strings.Builder
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf.Write(p)
	for {
		s := w.buf.String()
		idx := strings.IndexByte(s, '\n')
		if idx < 0 {
			break
		}
		line := strings.TrimRight(s[:idx], "\r")
		w.buf.Reset()
		w.buf.WriteString(s[idx+1:])
		if strings.TrimSpace(line) != "" {
			w.log.Infof("%s", line)
		}
	}
	return len(p), nil
}

// rotatingFile schreibt in eine Datei und archiviert sie nach Größe oder
// täglichem Zeitplan. Schreibvorgänge und Rotation laufen unter dem Mutex des
// Loggers.
type rotatingFile struct {
	path     string
	base     string // Pfad ohne Dateiendung, Grundlage der Archivnamen
	rotation string
	maxSize  int64
	maxKeep  int
	f        *os.File
	size     int64
	day      string
	now      func() time.Time
}

func newRotatingFile(path string, rot Rotation, now func() time.Time) (*rotatingFile, error) {
	if err := rot.Validate(); err != nil {
		return nil, err
	}
	if now == nil {
		now = time.Now
	}
	kind := rot.normalizedType()
	maxKeep := rot.MaxFiles
	if kind != rotationNone && maxKeep <= 0 {
		maxKeep = defaultMaxFiles
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	r := &rotatingFile{
		path:     path,
		base:     strings.TrimSuffix(path, filepath.Ext(path)),
		rotation: kind,
		maxSize:  rot.MaxFileSize,
		maxKeep:  maxKeep,
		f:        f,
		size:     info.Size(),
		day:      now().Format(dateLayout),
		now:      now,
	}
	if kind == rotationDaily {
		// Der vorhandene Inhalt gehört zu dem Tag, an dem zuletzt
		// geschrieben wurde. So rotiert eine über Nacht liegengelassene
		// Datei beim ersten Lauf, während ein Neustart am selben Tag keine
		// unnötige Rotation auslöst.
		r.day = info.ModTime().Format(dateLayout)
	}
	return r, nil
}

// Write schreibt die Zeile und rotiert vorher, wenn die Größenrotation greift.
// Eine fehlgeschlagene Rotation wird als Fehler gemeldet; die Zeile wird
// trotzdem geschrieben, sofern die aktive Datei wieder geöffnet werden konnte.
func (r *rotatingFile) Write(p []byte) (int, error) {
	var rotErr error
	if r.rotation == rotationSize && r.size+int64(len(p)) > r.maxSize {
		rotErr = r.rotate(r.now())
	}
	if r.f == nil {
		if err := r.openAppend(); err != nil {
			if rotErr != nil {
				return 0, fmt.Errorf("%v; Logdatei erneut öffnen: %w", rotErr, err)
			}
			return 0, err
		}
	}
	n, err := r.f.Write(p)
	r.size += int64(n)
	if err != nil {
		return n, err
	}
	return n, rotErr
}

// writeRaw schreibt ohne Rotationsprüfung. Er wird für die Meldung über eine
// fehlgeschlagene Rotation verwendet, damit daraus keine neue Rotation folgt.
func (r *rotatingFile) writeRaw(p []byte) error {
	if r.f == nil {
		if err := r.openAppend(); err != nil {
			return err
		}
	}
	n, err := r.f.Write(p)
	r.size += int64(n)
	return err
}

// rotate benennt die aktive Datei in eine Archivdatei um und öffnet eine neue
// aktive Datei. Vorhandene Archive werden gemäß max_files bereinigt.
func (r *rotatingFile) rotate(now time.Time) error {
	if r.rotation == rotationNone {
		return nil
	}
	if r.f != nil {
		_ = r.f.Close()
		r.f = nil
	}
	archive := r.archivePath(now)
	renameErr := os.Rename(r.path, archive)
	openErr := r.openAppend()
	if renameErr != nil {
		if openErr != nil {
			return fmt.Errorf("Logdatei rotieren: %v; aktive Datei erneut öffnen: %w", renameErr, openErr)
		}
		return fmt.Errorf("Logdatei nach %s umbenennen: %w", filepath.Base(archive), renameErr)
	}
	// Die aktive Datei ist umbenannt; der neue Inhalt beginnt bei 0 Byte.
	r.size = 0
	r.day = now.Format(dateLayout)
	if openErr != nil {
		return fmt.Errorf("neue Logdatei anlegen: %w", openErr)
	}
	if err := r.prune(); err != nil {
		return err
	}
	return nil
}

// archivePath liefert einen eindeutigen Archivnamen nach dem Muster
// Name_YYYYMMDD_HHMMSS.log.bak. Bei mehreren Rotationen in derselben Sekunde
// wird ein Zähler ergänzt; die Endung bleibt .log.bak.
func (r *rotatingFile) archivePath(now time.Time) string {
	stem := r.base + "_" + now.Format(archiveStamp)
	candidate := stem + archiveSuffix
	for i := 1; i < 1000; i++ {
		if _, err := os.Stat(candidate); err != nil {
			return candidate
		}
		candidate = fmt.Sprintf("%s_%03d%s", stem, i, archiveSuffix)
	}
	return fmt.Sprintf("%s_%d%s", stem, now.UnixNano(), archiveSuffix)
}

// prune löscht die ältesten Archivdateien, bis max_files eingehalten ist. Die
// aktive Logdatei wird nie gelöscht, weil nur Dateien mit Zeitstempel und der
// Endung .log.bak berücksichtigt werden.
func (r *rotatingFile) prune() error {
	if r.maxKeep <= 0 {
		return nil
	}
	dir := filepath.Dir(r.path)
	prefix := filepath.Base(r.base) + "_"
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var archives []string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if isArchiveName(name, prefix) {
			archives = append(archives, name)
		}
	}
	sort.Strings(archives)
	for len(archives) > r.maxKeep {
		victim := filepath.Join(dir, archives[0])
		if err := os.Remove(victim); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("Archivdatei %s entfernen: %w", victim, err)
		}
		archives = archives[1:]
	}
	return nil
}

// isArchiveName erkennt Dateien des Musters <prefix>YYYYMMDD_HHMMSS[_N].log.bak.
func isArchiveName(name, prefix string) bool {
	if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, archiveSuffix) {
		return false
	}
	stamp := strings.TrimSuffix(strings.TrimPrefix(name, prefix), archiveSuffix)
	// YYYYMMDD_HHMMSS = 15 Zeichen.
	if len(stamp) < 15 {
		return false
	}
	for i := 0; i < 15; i++ {
		if i == 8 {
			if stamp[i] != '_' {
				return false
			}
			continue
		}
		if stamp[i] < '0' || stamp[i] > '9' {
			return false
		}
	}
	if len(stamp) == 15 {
		return true
	}
	if stamp[15] != '_' || len(stamp) == 16 {
		return false
	}
	for i := 16; i < len(stamp); i++ {
		if stamp[i] < '0' || stamp[i] > '9' {
			return false
		}
	}
	return true
}

// openAppend öffnet die aktive Logdatei zum Anhängen.
func (r *rotatingFile) openAppend() error {
	f, err := os.OpenFile(r.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	r.f = f
	return nil
}

func (r *rotatingFile) Close() error {
	if r.f == nil {
		return nil
	}
	err := r.f.Close()
	r.f = nil
	return err
}

// nextMidnight liefert den Beginn des nächsten lokalen Kalendertags.
func nextMidnight(now time.Time) time.Time {
	loc := now.Location()
	return time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, loc)
}
