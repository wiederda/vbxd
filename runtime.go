// Package vbxd ist die Laufzeit für VBX-Programme im Dienstbetrieb.
//
// VBXD lädt eine .vbb-Maschinencode-Datei, führt sie in derselben VM wie VBXR
// aus und ergänzt Dienstfunktionen: Lebenszyklus (OnStart, OnStop, ...),
// Timer, Ereignisverarbeitung, Logging und HTTP-API. Die Betriebssystem-
// integration liegt in eigenen Dateien und ist von der Programmausführung
// getrennt.
package vbxd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"vbx-core/bytecode"
	"vbx-core/host"
	"vbx-core/jit"
	"vbx-core/value"
	"vbx-core/vbbsign"
	"vbx-core/vm"
	"vbxd/logging"
	"vbxd/timercalendar"
)

// Gründe für die Beendigung.
const (
	ReasonStop     = "stop"
	ReasonShutdown = "shutdown"
)

// ErrShutdownTimeout meldet eine Überschreitung des Beendigungs-Timeouts.
var ErrShutdownTimeout = errors.New("Beendigungs-Timeout überschritten")

// timerScheduleKind kennzeichnet die Art des Zeitplans eines Timers.
type timerScheduleKind uint8

const (
	timerScheduleInterval timerScheduleKind = iota
	timerScheduleDaily
	timerScheduleWeekly
	timerScheduleMonthly
	timerScheduleMonthlyWeekday
)

// timerSchedule ist eine unveränderliche Kopie des Zeitplans für eine
// Auslöse-Schleife. Sie wird beim Start der Schleife erzeugt, damit spätere
// Änderungen an der Definition die laufende Generation nicht beeinflussen.
type timerSchedule struct {
	kind     timerScheduleKind
	interval time.Duration
	oneShot  bool
	hour     int
	minute   int
	weekday  int // 1 = Montag ... 7 = Sonntag
	day      int // 1 ... 31
	nth      int // 1 ... 5 oder -1 ... -5 (n-ter Wochentag im Monat)
}

// timerEntry beschreibt die Definition eines Timers. Die Definition bleibt
// auch nach einem Stop erhalten; erst ein neuer Start ersetzt sie.
type timerEntry struct {
	name     string
	kind     timerScheduleKind
	interval time.Duration
	oneShot  bool

	// hour:minute ist die lokale Uhrzeit kalendergesteuerter Timer;
	// weekday (1-7) gilt für wöchentliche und monatliche Wochentags-Timer,
	// day (1-31) für monatliche Timer, nth (1-5 oder -1 bis -5) für
	// monatliche Wochentags-Timer.
	hour    int
	minute  int
	weekday int
	day     int
	nth     int

	// anchor ist der Startzeitpunkt der aktuellen Auslöse-Schleife. Für
	// Intervall- und einmalige Timer dient er der Kalenderansicht dazu, die
	// geplanten Ausführungstage (erste Auslösung anchor+interval) zu
	// berechnen. startTimerLocked setzt ihn unter timersMu.
	anchor time.Time

	enabled atomic.Bool
	warned  atomic.Bool

	// run serialisiert die Rückrufe dieses Timers über alle Generationen
	// hinweg. Ein Neustart darf nicht neben einem noch laufenden Rückruf
	// desselben Namens beginnen. Der Kanal hat die Kapazität 1; ein
	// Rückruf belegt ihn für die Dauer seiner Ausführung.
	run chan struct{}

	// stop und running werden ausschließlich unter Runtime.timersMu
	// verändert. Jeder Start erzeugt einen neuen Kanal, damit eine alte
	// Auslöse-Schleife nicht versehentlich eine neuere Generation stoppt.
	stop    chan struct{}
	running bool
}

// Runtime führt ein VBX-Programm im Dienstbetrieb aus.
type Runtime struct {
	cfg *Config
	log *logging.Logger

	vm    *vm.VM
	chunk *bytecode.Chunk

	// mu serialisiert die eigentliche Bytecode-Ausführung. Timer-Rückrufe
	// laufen jeweils auf einer eigenen Caller-VM (eigener Stapel), geben den
	// Mutex aber an Blockierstellen (Datei/Netz/DB/timer.Delay) und periodisch
	// (yield) frei. Dadurch kommen sich Timer desselben Dienstes nicht in die
	// Quere, während der gemeinsame Interpreterzustand weiterhin geschützt ist.
	mu sync.Mutex

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	timersMu sync.Mutex
	timers   map[string]*timerEntry

	// timerSlots begrenzt die Zahl gleichzeitig aktiver Timer-Rückrufe
	// (timers.max_concurrent). Ein Rückruf belegt den Platz, bis er
	// zurückkehrt - auch während eines blockierenden Builtins.
	timerSlots chan struct{}

	// builtinModuleMu enthält je freigegebenem Builtin-Modul eine eigene
	// Sperre. Sie schützt den Modulzustand (z. B. Verbindungsmaps), während
	// der Interpreter-Mutex an Blockierstellen freigegeben ist.
	builtinModuleMu sync.Map // Modulname -> *sync.Mutex

	apiMu      sync.Mutex
	api        APIServer
	apiPending *host.APIResponse
	pendingMu  sync.Mutex

	// apiActive steuert die Sichtbarkeit der API-Routen am gemeinsamen
	// HTTP-Listener. Der Listener selbst kann unabhängig davon für den
	// Timer-Kalender laufen.
	apiActive atomic.Bool

	paused   atomic.Bool
	stopping atomic.Bool
	started  atomic.Bool

	// startedAtNano speichert den Dienststartzeitpunkt (Unix-Nano) für den
	// internen Healthcheck.
	startedAtNano atomic.Int64

	// now sowie nextDaily, nextWeekly, nextMonthly und nextMonthlyWeekday
	// sind Testhaken für kalendergesteuerte Timer; im Betrieb nil.
	now                func() time.Time
	nextDaily          func(now time.Time, hour, minute int) time.Time
	nextWeekly         func(now time.Time, weekday, hour, minute int) time.Time
	nextMonthly        func(now time.Time, day, hour, minute int) time.Time
	nextMonthlyWeekday func(now time.Time, nth, weekday, hour, minute int) time.Time

	// apiFailed merkt, ob der letzte API-Initialisierungsversuch
	// fehlgeschlagen ist. Der Dienststart gilt dann als fehlgeschlagen, auch
	// wenn das Programm den Fehlerwert ignoriert. apiStartErr hält die
	// zugrunde liegende Ursache, damit der Dienststart sie in seinem einzelnen
	// Fehlerereignis nennt. Ein erfolgreicher Start oder ein abgeschlossener
	// Stop setzt beides zurück. Beide Felder werden unter apiMu gelesen und
	// geschrieben.
	apiFailed   atomic.Bool
	apiStartErr error
}

// NewRuntime erstellt eine Runtime für die angegebene Konfiguration.
func NewRuntime(cfg *Config, log *logging.Logger) (*Runtime, error) {
	if cfg == nil {
		return nil, errors.New("keine Konfiguration")
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if log == nil {
		return nil, errors.New("kein Logger")
	}
	if _, err := os.Stat(cfg.Program); err != nil {
		return nil, fmt.Errorf("Programm %s: %w", cfg.Program, err)
	}
	maxConcurrent := cfg.Timers.MaxConcurrent
	if maxConcurrent <= 0 {
		maxConcurrent = DefaultConfig().Timers.MaxConcurrent
	}
	return &Runtime{
		cfg:        cfg,
		log:        log,
		timers:     make(map[string]*timerEntry),
		timerSlots: make(chan struct{}, maxConcurrent),
	}, nil
}

// Start lädt das Programm, führt den Hauptteil aus und ruft OnStart auf.
//
// Der Hauptteil eines Dienstprogramms soll nur Definitionen, Konfiguration
// und die Einrichtung von Timern/API enthalten und danach zurückkehren.
func (r *Runtime) Start(ctx context.Context) error {
	if r.started.Load() {
		return errors.New("Runtime läuft bereits")
	}
	r.startedAtNano.Store(r.clock().UnixNano())
	if err := r.load(ctx); err != nil {
		return err
	}

	// Der Host muss vor dem Hauptteil gesetzt sein, damit api.* und timer.*
	// bereits während der Initialisierung funktionieren.
	host.Set(r)
	defer func() {
		if !r.started.Load() {
			host.Set(nil)
		}
	}()

	r.mu.Lock()
	err := r.vm.Run(r.chunk)
	r.mu.Unlock()
	if err != nil {
		return fmt.Errorf("Programmstart: %w", err)
	}

	// OnStart ist für Dienstprogramme verpflichtend; ein Fehler verhindert
	// einen erfolgreichen Start.
	if err := r.callLifecycle("OnStart", r.timeout()); err != nil {
		r.log.Errorf("%v", err)
		r.stopAllTimers()
		_ = r.stopHTTP(2 * time.Second)
		return fmt.Errorf("Dienststart fehlgeschlagen: %w", err)
	}
	if failed, cause := r.apiStartFailure(); failed {
		r.stopAllTimers()
		_ = r.stopHTTP(2 * time.Second)
		if cause != nil {
			return fmt.Errorf("Dienststart fehlgeschlagen: HTTP-API konnte nicht gestartet werden: %w", cause)
		}
		return errors.New("Dienststart fehlgeschlagen: HTTP-API konnte nicht gestartet werden")
	}
	// Ein aktivierter Timer-Kalender startet den gemeinsamen HTTP-Listener
	// unabhängig von api.Start(). Läuft der Listener bereits (weil die VBB
	// api.Start() aufgerufen hat), wird derselbe Listener mitgenutzt.
	if r.cfg.Calendar.Enabled {
		if err := r.startCalendarHTTP(); err != nil {
			r.stopAllTimers()
			_ = r.stopHTTP(2 * time.Second)
			return fmt.Errorf("Dienststart fehlgeschlagen: Timer-Kalender konnte nicht gestartet werden: %w", err)
		}
	}

	r.started.Store(true)
	// Erfolgreiche Start- und Beendigungsmeldungen gehören nicht in das
	// Windows-Anwendungsprotokoll; der SCM dokumentiert den Lebenszyklus im
	// Systemprotokoll. Für die Diagnose stehen sie im Datei-Log.
	r.log.Lifecyclef("Dienst '%s' wurde erfolgreich gestartet.", r.serviceName())
	return nil
}

func (r *Runtime) load(ctx context.Context) error {
	data, err := os.ReadFile(r.cfg.Program)
	if err != nil {
		return err
	}
	// Verbindliche Signaturprüfung vor dem Laden und damit vor jeder
	// Ausführung. Geprüft werden genau die Bytes, die anschließend geladen
	// werden; dadurch gibt es kein Zeitfenster zwischen Prüfung und Ausführung.
	publisher, err := r.verifyProgram(data)
	if err != nil {
		return err
	}
	r.log.Infof("Signatur geprüft: Herausgeber %s (Fingerabdruck %s)", publisher.Name, publisher.Fingerprint)

	chunk, prog, err := jit.LoadRunFile(bytes.NewReader(data))
	if err != nil {
		return err
	}
	if prog == nil {
		return errors.New("Datei enthält keinen vorab erzeugten Maschinencode; bitte mit 'vbxc build' erzeugen")
	}
	mode := chunk.RuntimeMode()
	if mode != bytecode.ModeService {
		return fmt.Errorf("Die Datei %s ist nicht für den Dienstbetrieb kompiliert (Modus %q); bitte mit 'vbxc build windows|linux ... -service' neu erzeugen", r.cfg.Program, mode)
	}
	for _, proc := range []string{"OnStart", "OnStop"} {
		if !chunk.HasProc(proc) {
			return fmt.Errorf("Dienstprogramm %s: verpflichtende Prozedur %s fehlt", r.cfg.Program, proc)
		}
	}
	r.ctx, r.cancel = context.WithCancel(ctx)
	r.chunk = chunk
	r.vm = vm.New()
	r.vm.Out = r.log.Writer()
	r.vm.SetJIT(prog)
	return nil
}

// verifyProgram prüft die Programmdaten gegen die Signaturdatei und die
// konfigurierten Herausgeber. Die Prüfung ist Pflicht: Es gibt weder eine
// Konfigurationsoption noch einen alternativen Startweg, der sie überspringt.
func (r *Runtime) verifyProgram(data []byte) (vbbsign.Publisher, error) {
	entries, err := r.cfg.TrustedKeyEntries()
	if err != nil {
		return vbbsign.Publisher{}, fmt.Errorf("Signaturprüfung nicht möglich: %w", err)
	}
	publishers, err := vbbsign.LoadTrustedPublishers(entries)
	if err != nil {
		return vbbsign.Publisher{}, fmt.Errorf("Signaturprüfung nicht möglich: %w", err)
	}
	publisher, err := vbbsign.VerifyBytes(r.cfg.Program, data, publishers)
	if err != nil {
		return vbbsign.Publisher{}, fmt.Errorf("Signaturprüfung fehlgeschlagen: %w", err)
	}
	return publisher, nil
}

func (r *Runtime) timeout() time.Duration {
	return time.Duration(r.cfg.ShutdownTimeout) * time.Millisecond
}

// serviceName liefert den Dienstnamen für Meldungen im Datei-Log.
func (r *Runtime) serviceName() string {
	if r != nil && r.cfg != nil && strings.TrimSpace(r.cfg.Name) != "" {
		return r.cfg.Name
	}
	return "vbxd"
}

// Logger liefert den Logger der Runtime (host.Host-Schnittstelle).
func (r *Runtime) Logger() host.Logger { return r.log }

// blockierendeBuiltinModule führt die Namensräume, deren Funktionen Datei-,
// Netzwerk- oder Prozesszugriffe ausführen und daher beliebig lange dauern
// können. Für sie gibt die Runtime den Ausführungs-Mutex während des Aufrufs
// frei, damit andere Timer desselben Dienstes weiterlaufen. Funktionen ohne
// Eintrag (z. B. math, string, array, json) gelten als schnell und bleiben
// unter dem Mutex; das ist die sichere Voreinstellung.
var blockierendeBuiltinModule = map[string]bool{
	"file":      true,
	"folder":    true,
	"net":       true,
	"websocket": true,
	"smtp":      true,
	"sftp":      true,
	"ssh":       true,
	"geo":       true,
	"acme":      true,
	"kuma":      true,
	"git":       true,
	"db":        true,
	"ad":        true,
	"service":   true,
	"proc":      true,
	"cert":      true,
	"keystore":  true,
	"export":    true,
	"picture":   true,
	"7z":        true,
	"makemkv":   true,
	"template":  true,
	"reg":       true,
	"computer":  true,
	"timer":     true,
	"api":       true,
}

func builtinBlockiert(module string) bool {
	return blockierendeBuiltinModule[strings.ToLower(module)]
}

// builtinModuleConcurrent führt die freigegebenen Module, deren Builtins
// bereits intern synchronisiert sind. Timer- und API-Funktionen delegieren an
// geschützte Runtime-Zustände; sie brauchen keine zusätzliche Modulsperre.
// Alle übrigen freigegebenen Module werden je Modul serialisiert, damit
// packageweite Zustände (z. B. Verbindungsmaps oder letzte Statuswerte) nicht
// gleichzeitig verändert werden.
var builtinModuleConcurrent = map[string]bool{
	"timer": true,
	"api":   true,
}

// newCallVM erzeugt eine VM für einen Timer-Rückruf. Sie teilt Programm und
// globale Umgebung mit der Haupt-VM, hat aber einen eigenen Stapel. Die Hooks
// geben den Mutex an Blockierstellen frei, damit Timer desselben Dienstes
// einander nicht anhalten.
func (r *Runtime) newCallVM() *vm.VM {
	caller := r.vm.NewCaller()
	if caller == nil {
		return nil
	}
	caller.SetYield(r.yieldExecution)
	caller.SetBuiltinGate(r.gateBuiltin)
	return caller
}

// yieldExecution gibt den Ausführungs-Mutex kurz frei. Der Aufrufer hält ihn
// bereits; nach dem Wiederanfordern läuft genau dieser Rückruf weiter. Dadurch
// bekommen andere Timer desselben Dienstes auch bei CPU-intensiven Schleifen
// regelmäßig Ausführungszeit.
func (r *Runtime) yieldExecution() {
	r.mu.Unlock()
	r.mu.Lock()
}

// gateBuiltin führt ein Builtin aus. Blockierende Namensräume laufen ohne den
// Ausführungs-Mutex, damit ein langer Datei-, Netzwerk- oder Datenbankzugriff
// die übrigen Timer nicht anhält. Gleichzeitige Aufrufe in dasselbe Modul
// werden über eine Modulsperre serialisiert; so bleiben packageweite
// Modulzustände geschützt. Enthält ein Aufruf veränderliche Werte (Array, Map,
// Objekt, Bytes), bleibt der Interpreter-Mutex gehalten, weil der Rückruf sonst
// gleichzeitig auf gemeinsame Globals zugreifen könnte.
func (r *Runtime) gateBuiltin(name, module string, args []value.Value, call func([]value.Value) value.Value) value.Value {
	if !builtinBlockiert(module) || hasMutableBuiltinArg(args) {
		return call(args)
	}
	key := strings.ToLower(module)
	r.mu.Unlock()
	defer r.mu.Lock()
	if builtinModuleConcurrent[key] {
		return call(args)
	}
	lock := r.builtinModuleLock(key)
	lock.Lock()
	defer lock.Unlock()
	return call(args)
}

// builtinModuleLock liefert die Modulsperre, die den Modulzustand während
// eines freigegebenen Builtin-Aufrufs schützt.
func (r *Runtime) builtinModuleLock(module string) *sync.Mutex {
	lock, _ := r.builtinModuleMu.LoadOrStore(module, &sync.Mutex{})
	return lock.(*sync.Mutex)
}

// hasMutableBuiltinArg meldet, ob ein Argument veränderlichen, gemeinsam
// genutzten Zustand enthält. Solche Werte sind Referenzen in die globale
// Umgebung und dürfen nicht außerhalb des Interpreter-Mutex verarbeitet werden.
func hasMutableBuiltinArg(args []value.Value) bool {
	for _, arg := range args {
		switch arg.Kind {
		case value.KindArr, value.KindArr2D, value.KindObj, value.KindMap, value.KindBytes:
			return true
		}
	}
	return false
}

// Started meldet, ob das Programm erfolgreich gestartet wurde.
func (r *Runtime) Started() bool { return r.started.Load() }

// Paused meldet, ob der Dienst pausiert ist.
func (r *Runtime) Paused() bool { return r.paused.Load() }

// Pause pausiert die Timer-Auslösung und ruft OnPause auf. Laufende Aufgaben
// werden nicht unterbrochen; die API bedient weiterhin Anfragen.
func (r *Runtime) Pause() error {
	if r.stopping.Load() {
		return errors.New("Dienst wird beendet")
	}
	r.paused.Store(true)
	r.log.Infof("Dienst pausiert")
	return r.callLifecycle("OnPause", r.timeout())
}

// Continue setzt den Dienst nach Pause fort und ruft OnContinue auf.
func (r *Runtime) Continue() error {
	if r.stopping.Load() {
		return errors.New("Dienst wird beendet")
	}
	r.paused.Store(false)
	r.log.Infof("Dienst fortgesetzt")
	return r.callLifecycle("OnContinue", r.timeout())
}

// Shutdown beendet den Dienst kontrolliert.
//
// Reihenfolge: API stoppen (keine neuen Anfragen mehr), keine neuen Timer,
// OnShutdown (beim Herunterfahren des Systems), OnStop, Ressourcen freigeben.
// Jeder VBX-Aufruf ist durch das Beendigungs-Timeout begrenzt; ein blockierter
// Aufruf verhindert die Freigabe nicht.
func (r *Runtime) Shutdown(ctx context.Context, reason string) error {
	if !r.stopping.CompareAndSwap(false, true) {
		return nil
	}
	timeout := r.timeout()
	if deadline, ok := ctx.Deadline(); ok {
		if d := time.Until(deadline); d < timeout {
			timeout = d
		}
	}
	if timeout <= 0 {
		timeout = time.Second
	}
	deadline := time.Now().Add(timeout)
	if reason == ReasonShutdown {
		r.log.Lifecyclef("System-Shutdown für Dienst '%s' eingeleitet (Timeout %s).", r.serviceName(), timeout)
	} else {
		r.log.Lifecyclef("Beendigung eingeleitet (%s, Timeout %s)", reason, timeout)
	}

	// 1./2./3. Gemeinsamen HTTP-Listener kontrolliert beenden (API und
	// gegebenenfalls Timer-Kalender); keine neuen HTTP-Anfragen mehr.
	if err := r.stopHTTP(time.Until(deadline)); err != nil {
		r.log.Warnf("HTTP-Server beim Beenden: %v", err)
	}

	// 4. Keine neuen Timer-Auslösungen mehr. Laufende Rückrufe werden vor den
	// Abschlussprozeduren abgewartet, damit OnStop/OnShutdown nicht mitten in
	// einen laufenden Handler geraten. Ein blockierter Rückruf darf das
	// Herunterfahren nicht unbegrenzt aufhalten (Warnung bei Timeout).
	r.stopAllTimers()
	r.waitTimers(time.Until(deadline))

	var firstErr error
	// OnShutdown nur beim Herunterfahren des Betriebssystems.
	if reason == ReasonShutdown {
		if err := r.callLifecycle("OnShutdown", time.Until(deadline)); err != nil {
			r.log.Errorf("%v", err)
			firstErr = err
		}
	}

	// 4. OnStop; ein Fehler verhindert die Freigabe nicht.
	if err := r.callLifecycle("OnStop", time.Until(deadline)); err != nil {
		r.log.Errorf("%v", err)
		if firstErr == nil {
			firstErr = err
		}
		if errors.Is(err, context.DeadlineExceeded) || time.Until(deadline) <= 0 {
			firstErr = fmt.Errorf("%w: %v", ErrShutdownTimeout, err)
		}
	}

	// 5./6. Timerdefinitionen freigeben; das Log schließt der Aufrufer.
	// Laufende Rückrufe wurden bereits oben abgewartet.
	r.clearTimers()
	r.started.Store(false)
	host.Set(nil)
	if r.cancel != nil {
		r.cancel()
	}
	if firstErr != nil {
		// Fehler beim Beenden gehören ins Anwendungsprotokoll; die
		// Einzelheiten stehen bereits im Datei-Log.
		r.log.Lifecyclef("Beendigung von Dienst '%s' (%s) mit Fehlern abgeschlossen: %v", r.serviceName(), reason, firstErr)
		r.log.EventServiceStopFailed(firstErr)
	} else {
		r.log.Lifecyclef("Dienst '%s' wurde beendet (%s).", r.serviceName(), reason)
	}
	return firstErr
}

// callLifecycle ruft eine Lebenszyklusprozedur mit Timeout auf. Fehlt eine
// optionale Prozedur, ist das kein Fehler; OnStart/OnStop werden bereits beim
// Laden erzwungen.
func (r *Runtime) callLifecycle(name string, timeout time.Duration) error {
	if r.vm == nil {
		return nil
	}
	if timeout <= 0 {
		timeout = time.Second
	}
	done := make(chan error, 1)
	go func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if !r.vm.HasProc(name) {
			done <- nil
			return
		}
		_, err := r.vm.CallProc(name, nil)
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		return nil
	case <-time.After(timeout):
		return fmt.Errorf("%s: %w (nach %s)", name, ErrShutdownTimeout, timeout)
	}
}

// ---------- Timer ----------

// Jede Runtime besitzt ihre eigene Timerverwaltung und eigene Auslöseschleifen.
// Ein VBXD-Dienst läuft in einem eigenen Prozess; Timer unterschiedlicher
// Dienste teilen sich daher weder Namen noch Zeitplan und können sich nicht
// gegenseitig verzögern.
//
// Auch innerhalb einer Runtime laufen die Timer unabhängig: Jeder Timer hat
// seine eigene Goroutine, und jeder Rückruf läuft auf einer eigenen Caller-VM.
// Der Ausführungs-Mutex schützt den gemeinsamen Interpreterzustand, wird aber
// an blockierenden Builtins und periodisch (yield) freigegeben. Ein langer
// Datei-, Netzwerk- oder Datenbankzugriff hält die übrigen Timer desselben
// Dienstes daher nicht an. Ein einzelner Timer löst sich nicht selbst erneut
// aus, solange sein Rückruf noch läuft (seine Schleife wartet auf das Ende).
// Das gilt auch über einen Neustart hinweg: Ein Name ist immer nur einmal
// aktiv, und ein neuer Rückruf beginnt erst nach dem Ende des vorigen.

// Timer teilen sich dieselbe Verwaltung und kennen fünf Zeitplanarten:
//   - Intervall-Timer (timer.Start, timer.StartOnce): Auslösung nach Ablauf
//     des Intervalls, optional einmalig.
//   - Tägliche Timer (timer.StartDaily): Auslösung jeden Tag zur festgelegten
//     lokalen Uhrzeit, unabhängig vom Startzeitpunkt des Dienstes.
//   - Wöchentliche Timer (timer.StartWeekly): Auslösung am angegebenen
//     Wochentag zur lokalen Uhrzeit.
//   - Monatliche Timer (timer.StartMonthly): Auslösung am angegebenen
//     Monatstag zur lokalen Uhrzeit; Monate ohne diesen Tag werden übersprungen.
//   - Monatliche Wochentags-Timer (timer.StartMonthlyWeekday): Auslösung am
//     n-ten Wochentag im Monat (n = 1 bis 5 oder -1 bis -5 für den n-ten von
//     hinten); Monate ohne diesen Termin werden übersprungen.
//
// timerKey bildet den Schlüssel der Timermap. Timer-Namen werden innerhalb
// eines Dienstes ohne Beachtung der Groß-/Kleinschreibung verglichen.
func timerKey(name string) string { return strings.ToLower(name) }

// schedule liefert eine Kopie des Zeitplans für eine neue Auslöse-Schleife.
func (e *timerEntry) schedule() timerSchedule {
	return timerSchedule{
		kind:     e.kind,
		interval: e.interval,
		oneShot:  e.oneShot,
		hour:     e.hour,
		minute:   e.minute,
		weekday:  e.weekday,
		day:      e.day,
		nth:      e.nth,
	}
}

// startTimerDefinition legt eine Timer-Definition an oder ersetzt eine
// vorhandene und startet eine neue Auslöse-Schleife. Die vorhandene Schleife
// wird vorher beendet; ein noch laufender Rückruf bleibt davon unberührt.
func (r *Runtime) startTimerDefinition(name string, apply func(*timerEntry)) error {
	r.timersMu.Lock()
	defer r.timersMu.Unlock()
	if r.stopping.Load() {
		return errors.New("Dienst wird beendet")
	}
	key := timerKey(name)
	entry, ok := r.timers[key]
	if !ok {
		entry = &timerEntry{name: name, run: make(chan struct{}, 1)}
		r.timers[key] = entry
	} else {
		r.stopTimerLocked(entry)
	}
	apply(entry)
	r.startTimerLocked(entry)
	return nil
}

func validateTimerClock(hour, minute int) error {
	if hour < 0 || hour > 23 || minute < 0 || minute > 59 {
		return fmt.Errorf("Uhrzeit außerhalb des gültigen Bereichs (00:00 bis 23:59)")
	}
	return nil
}

// TimerStart erstellt einen Timer oder aktualisiert einen vorhandenen. Ein
// erneuter Start erzeugt keinen zweiten Timer, sondern übernimmt das neue
// Intervall und aktiviert die Auslösung.
func (r *Runtime) TimerStart(name string, interval time.Duration, oneShot bool) error {
	if name == "" {
		return errors.New("Name darf nicht leer sein")
	}
	if interval <= 0 {
		return errors.New("Intervall muss größer als 0 sein")
	}
	if err := r.startTimerDefinition(name, func(entry *timerEntry) {
		entry.kind = timerScheduleInterval
		entry.interval = interval
		entry.oneShot = oneShot
		entry.hour = 0
		entry.minute = 0
		entry.weekday = 0
		entry.day = 0
		entry.nth = 0
	}); err != nil {
		return err
	}

	r.log.Debugf("Timer '%s' gestartet (Intervall %s, oneShot=%v)", name, interval, oneShot)
	return nil
}

// TimerStartOnce startet einen Timer, der einmalig nach der angegebenen
// Verzögerung ausgelöst wird. Die Definition bleibt danach für ein späteres
// Restart erhalten.
func (r *Runtime) TimerStartOnce(name string, delay time.Duration) error {
	if err := r.TimerStart(name, delay, true); err != nil {
		return err
	}
	r.log.Debugf("Timer '%s' einmalig gestartet (Verzögerung %s)", name, delay)
	return nil
}

// TimerStartDaily erstellt einen Timer, der täglich zur angegebenen lokalen
// Uhrzeit ausgelöst wird, oder aktualisiert einen vorhandenen. Ein erneuter
// Start erzeugt keinen zweiten Timer, sondern übernimmt Uhrzeit und Typ.
func (r *Runtime) TimerStartDaily(name string, hour, minute int) error {
	if name == "" {
		return errors.New("Name darf nicht leer sein")
	}
	if err := validateTimerClock(hour, minute); err != nil {
		return err
	}
	if err := r.startTimerDefinition(name, func(entry *timerEntry) {
		entry.kind = timerScheduleDaily
		entry.hour = hour
		entry.minute = minute
		entry.interval = 0
		entry.oneShot = false
		entry.weekday = 0
		entry.day = 0
		entry.nth = 0
	}); err != nil {
		return err
	}

	r.log.Debugf("Timer '%s' gestartet (täglich %s)", name, host.FormatDailyTime(hour, minute))
	return nil
}

// TimerStartWeekly erstellt einen Timer, der wöchentlich am angegebenen
// Wochentag (1 = Montag bis 7 = Sonntag) zur lokalen Uhrzeit ausgelöst wird,
// oder aktualisiert einen vorhandenen.
func (r *Runtime) TimerStartWeekly(name string, weekday, hour, minute int) error {
	if name == "" {
		return errors.New("Name darf nicht leer sein")
	}
	if weekday < 1 || weekday > 7 {
		return fmt.Errorf("Wochentag außerhalb des gültigen Bereichs (1 = Montag bis 7 = Sonntag)")
	}
	if err := validateTimerClock(hour, minute); err != nil {
		return err
	}
	if err := r.startTimerDefinition(name, func(entry *timerEntry) {
		entry.kind = timerScheduleWeekly
		entry.weekday = weekday
		entry.hour = hour
		entry.minute = minute
		entry.interval = 0
		entry.oneShot = false
		entry.day = 0
		entry.nth = 0
	}); err != nil {
		return err
	}

	r.log.Debugf("Timer '%s' gestartet (wöchentlich %s %s)", name, host.FormatWeekday(weekday), host.FormatDailyTime(hour, minute))
	return nil
}

// TimerStartMonthly erstellt einen Timer, der monatlich am angegebenen Tag
// (1 bis 31) zur lokalen Uhrzeit ausgelöst wird, oder aktualisiert einen
// vorhandenen. In Monaten ohne diesen Tag entfällt der Lauf.
func (r *Runtime) TimerStartMonthly(name string, day, hour, minute int) error {
	if name == "" {
		return errors.New("Name darf nicht leer sein")
	}
	if day < 1 || day > 31 {
		return fmt.Errorf("Monatstag außerhalb des gültigen Bereichs (1 bis 31)")
	}
	if err := validateTimerClock(hour, minute); err != nil {
		return err
	}
	if err := r.startTimerDefinition(name, func(entry *timerEntry) {
		entry.kind = timerScheduleMonthly
		entry.day = day
		entry.hour = hour
		entry.minute = minute
		entry.interval = 0
		entry.oneShot = false
		entry.weekday = 0
		entry.nth = 0
	}); err != nil {
		return err
	}

	r.log.Debugf("Timer '%s' gestartet (monatlich Tag %d %s)", name, day, host.FormatDailyTime(hour, minute))
	return nil
}

// TimerStartMonthlyWeekday erstellt einen Timer, der monatlich am n-ten
// Wochentag (n = 1 bis 5 für den n-ten von vorn, -1 bis -5 für den n-ten von
// hinten; weekday 1 = Montag bis 7 = Sonntag) zur lokalen Uhrzeit ausgelöst
// wird, oder aktualisiert einen vorhandenen. Monate ohne diesen Termin werden
// übersprungen.
func (r *Runtime) TimerStartMonthlyWeekday(name string, nth, weekday, hour, minute int) error {
	if name == "" {
		return errors.New("Name darf nicht leer sein")
	}
	if nth == 0 || nth < -5 || nth > 5 {
		return fmt.Errorf("Wochentag im Monat außerhalb des gültigen Bereichs (1 bis 5 oder -1 bis -5)")
	}
	if weekday < 1 || weekday > 7 {
		return fmt.Errorf("Wochentag außerhalb des gültigen Bereichs (1 = Montag bis 7 = Sonntag)")
	}
	if err := validateTimerClock(hour, minute); err != nil {
		return err
	}
	if err := r.startTimerDefinition(name, func(entry *timerEntry) {
		entry.kind = timerScheduleMonthlyWeekday
		entry.nth = nth
		entry.weekday = weekday
		entry.hour = hour
		entry.minute = minute
		entry.interval = 0
		entry.oneShot = false
		entry.day = 0
	}); err != nil {
		return err
	}

	r.log.Debugf("Timer '%s' gestartet (monatlich %d. %s %s)", name, nth, host.FormatWeekday(weekday), host.FormatDailyTime(hour, minute))
	return nil
}

// TimerDaily liefert die Uhrzeit eines täglichen Timers.
func (r *Runtime) TimerDaily(name string) (int, int, error) {
	r.timersMu.Lock()
	defer r.timersMu.Unlock()
	entry, ok := r.timers[timerKey(name)]
	if !ok {
		return 0, 0, fmt.Errorf("Timer '%s' existiert nicht", name)
	}
	if entry.kind != timerScheduleDaily {
		if entry.kind == timerScheduleInterval {
			return 0, 0, fmt.Errorf("Timer '%s' ist ein Intervall-Timer", name)
		}
		return 0, 0, fmt.Errorf("Timer '%s' ist kein täglicher Timer", name)
	}
	return entry.hour, entry.minute, nil
}

// TimerWeekly liefert Wochentag (1 = Montag bis 7 = Sonntag) und Uhrzeit eines
// wöchentlichen Timers.
func (r *Runtime) TimerWeekly(name string) (int, int, int, error) {
	r.timersMu.Lock()
	defer r.timersMu.Unlock()
	entry, ok := r.timers[timerKey(name)]
	if !ok {
		return 0, 0, 0, fmt.Errorf("Timer '%s' existiert nicht", name)
	}
	if entry.kind != timerScheduleWeekly {
		return 0, 0, 0, fmt.Errorf("Timer '%s' ist kein wöchentlicher Timer", name)
	}
	return entry.weekday, entry.hour, entry.minute, nil
}

// TimerMonthly liefert Monatstag und Uhrzeit eines monatlichen Timers.
func (r *Runtime) TimerMonthly(name string) (int, int, int, error) {
	r.timersMu.Lock()
	defer r.timersMu.Unlock()
	entry, ok := r.timers[timerKey(name)]
	if !ok {
		return 0, 0, 0, fmt.Errorf("Timer '%s' existiert nicht", name)
	}
	if entry.kind != timerScheduleMonthly {
		return 0, 0, 0, fmt.Errorf("Timer '%s' ist kein monatlicher Timer", name)
	}
	return entry.day, entry.hour, entry.minute, nil
}

// TimerMonthlyWeekday liefert Nummer, Wochentag (1 = Montag bis 7 = Sonntag)
// und Uhrzeit eines monatlichen Wochentags-Timers.
func (r *Runtime) TimerMonthlyWeekday(name string) (int, int, int, int, error) {
	r.timersMu.Lock()
	defer r.timersMu.Unlock()
	entry, ok := r.timers[timerKey(name)]
	if !ok {
		return 0, 0, 0, 0, fmt.Errorf("Timer '%s' existiert nicht", name)
	}
	if entry.kind != timerScheduleMonthlyWeekday {
		return 0, 0, 0, 0, fmt.Errorf("Timer '%s' ist kein monatlicher Wochentags-Timer", name)
	}
	return entry.nth, entry.weekday, entry.hour, entry.minute, nil
}

// timerCalendarSnapshot liefert eine lesende Momentaufnahme aller
// registrierten Timer für die Kalenderansicht. Es wird keine zweite
// Timerverwaltung angelegt und kein Timer verändert.
func (r *Runtime) timerCalendarSnapshot() []timercalendar.Timer {
	r.timersMu.Lock()
	defer r.timersMu.Unlock()
	out := make([]timercalendar.Timer, 0, len(r.timers))
	for _, entry := range r.timers {
		timer := timercalendar.Timer{
			Name:    entry.name,
			Enabled: entry.enabled.Load(),
			Kind:    timerCalendarKind(entry.kind, entry.oneShot),
			Hour:    entry.hour,
			Minute:  entry.minute,
			Weekday: entry.weekday,
			Day:     entry.day,
			Nth:     entry.nth,
		}
		if entry.kind == timerScheduleInterval {
			timer.Interval = entry.interval
			timer.Anchor = entry.anchor
		}
		out = append(out, timer)
	}
	return out
}

// timerCalendarKind übersetzt die interne Zeitplanart in die Art der
// Kalender-Momentaufnahme.
func timerCalendarKind(kind timerScheduleKind, oneShot bool) timercalendar.Kind {
	switch kind {
	case timerScheduleInterval:
		if oneShot {
			return timercalendar.KindOnce
		}
		return timercalendar.KindInterval
	case timerScheduleDaily:
		return timercalendar.KindDaily
	case timerScheduleWeekly:
		return timercalendar.KindWeekly
	case timerScheduleMonthly:
		return timercalendar.KindMonthly
	case timerScheduleMonthlyWeekday:
		return timercalendar.KindMonthlyWeekday
	default:
		return ""
	}
}

// TimerStop stoppt einen Timer. Definition und Zeitplan bleiben erhalten,
// damit Restart den Timer später wieder aufnehmen kann.
func (r *Runtime) TimerStop(name string) error {
	r.timersMu.Lock()
	entry, ok := r.timers[timerKey(name)]
	if !ok {
		r.timersMu.Unlock()
		return fmt.Errorf("Timer '%s' existiert nicht", name)
	}
	r.stopTimerLocked(entry)
	entry.enabled.Store(false)
	r.timersMu.Unlock()

	r.log.Debugf("Timer '%s' gestoppt", name)
	return nil
}

// TimerStopAll stoppt alle Timer, behält aber ihre Definitionen.
func (r *Runtime) TimerStopAll() error {
	r.timersMu.Lock()
	for _, entry := range r.timers {
		r.stopTimerLocked(entry)
		entry.enabled.Store(false)
	}
	r.timersMu.Unlock()
	return nil
}

// TimerRestart startet einen Timer mit seinem zuletzt gespeicherten Zeitplan
// neu (Intervall, einmalig, täglich, wöchentlich oder monatlich, auch mit
// Wochentag im Monat).
func (r *Runtime) TimerRestart(name string) error {
	if r.stopping.Load() {
		return errors.New("Dienst wird beendet")
	}
	r.timersMu.Lock()
	if r.stopping.Load() {
		r.timersMu.Unlock()
		return errors.New("Dienst wird beendet")
	}
	entry, ok := r.timers[timerKey(name)]
	if !ok {
		r.timersMu.Unlock()
		return fmt.Errorf("Timer '%s' existiert nicht", name)
	}
	r.stopTimerLocked(entry)
	r.startTimerLocked(entry)
	r.timersMu.Unlock()
	return nil
}

// TimerSetInterval ändert das Intervall eines Timers. Ein laufender Timer
// beginnt die Zeitmessung neu; ein gestoppter Timer übernimmt nur den neuen
// Wert und bleibt gestoppt. Kalendergesteuerte Timer haben kein Intervall.
func (r *Runtime) TimerSetInterval(name string, interval time.Duration) error {
	if interval <= 0 {
		return errors.New("Intervall muss größer als 0 sein")
	}
	if r.stopping.Load() {
		return errors.New("Dienst wird beendet")
	}
	r.timersMu.Lock()
	if r.stopping.Load() {
		r.timersMu.Unlock()
		return errors.New("Dienst wird beendet")
	}
	entry, ok := r.timers[timerKey(name)]
	if !ok {
		r.timersMu.Unlock()
		return fmt.Errorf("Timer '%s' existiert nicht", name)
	}
	if entry.kind != timerScheduleInterval {
		r.timersMu.Unlock()
		return fmt.Errorf("Timer '%s' ist kein Intervall-Timer und hat kein Intervall", name)
	}
	entry.interval = interval
	if entry.running {
		r.stopTimerLocked(entry)
		r.startTimerLocked(entry)
	}
	r.timersMu.Unlock()
	return nil
}

// TimerSetEnabled aktiviert oder deaktiviert einen Timer. Ein deaktivierter
// Timer behält Definition und Intervall.
func (r *Runtime) TimerSetEnabled(name string, enabled bool) error {
	if enabled && r.stopping.Load() {
		return errors.New("Dienst wird beendet")
	}
	r.timersMu.Lock()
	if enabled && r.stopping.Load() {
		r.timersMu.Unlock()
		return errors.New("Dienst wird beendet")
	}
	entry, ok := r.timers[timerKey(name)]
	if !ok {
		r.timersMu.Unlock()
		return fmt.Errorf("Timer '%s' existiert nicht", name)
	}
	if enabled {
		if !entry.running {
			r.startTimerLocked(entry)
		} else {
			entry.enabled.Store(true)
		}
	} else {
		r.stopTimerLocked(entry)
		entry.enabled.Store(false)
	}
	r.timersMu.Unlock()
	return nil
}

// TimerExists meldet, ob ein Timer registriert ist.
func (r *Runtime) TimerExists(name string) bool {
	r.timersMu.Lock()
	defer r.timersMu.Unlock()
	_, ok := r.timers[timerKey(name)]
	return ok
}

// TimerEnabled liefert den Aktivierungsstatus eines Timers.
func (r *Runtime) TimerEnabled(name string) (bool, error) {
	r.timersMu.Lock()
	defer r.timersMu.Unlock()
	entry, ok := r.timers[timerKey(name)]
	if !ok {
		return false, fmt.Errorf("Timer '%s' existiert nicht", name)
	}
	return entry.enabled.Load(), nil
}

// TimerInterval liefert das aktuelle Intervall eines Timers.
func (r *Runtime) TimerInterval(name string) (time.Duration, error) {
	r.timersMu.Lock()
	defer r.timersMu.Unlock()
	entry, ok := r.timers[timerKey(name)]
	if !ok {
		return 0, fmt.Errorf("Timer '%s' existiert nicht", name)
	}
	if entry.kind != timerScheduleInterval {
		return 0, fmt.Errorf("Timer '%s' ist kein Intervall-Timer und hat kein Intervall", name)
	}
	return entry.interval, nil
}

// startTimerLocked startet eine neue Auslöse-Schleife. Der Aufrufer hält
// timersMu.
func (r *Runtime) startTimerLocked(entry *timerEntry) {
	stop := make(chan struct{})
	entry.stop = stop
	entry.running = true
	entry.enabled.Store(true)
	entry.warned.Store(false)
	// Der Zeitpunkt des Schleifenstarts ist zugleich der Bezugspunkt für die
	// Intervalle und für die Kalenderansicht (erste Auslösung nach einem
	// Intervall). TimerRestart und ein erneutes Aktivieren erzeugen eine neue
	// Schleife und damit einen neuen Bezugspunkt.
	entry.anchor = r.clock()
	schedule := entry.schedule()
	r.wg.Add(1)
	if schedule.kind == timerScheduleInterval {
		go r.runTimer(entry, schedule.interval, schedule.oneShot, stop)
		return
	}
	go r.runCalendarTimer(entry, schedule, stop)
}

// stopTimerLocked beendet die aktuelle Auslöse-Schleife. Der Aufrufer hält
// timersMu.
func (r *Runtime) stopTimerLocked(entry *timerEntry) {
	if entry.running {
		close(entry.stop)
		entry.running = false
	}
}

// stopAllTimers beendet alle Timer, behält aber ihre Definitionen. Dadurch
// können OnStop und timer.StopAll weiterhin auf die Timer zugreifen, ohne dass
// ein bereits vom Herunterfahren gestoppter Timer als unbekannt gilt.
func (r *Runtime) stopAllTimers() {
	r.timersMu.Lock()
	for _, entry := range r.timers {
		r.stopTimerLocked(entry)
		entry.enabled.Store(false)
	}
	r.timersMu.Unlock()
}

// clearTimers entfernt nach dem Lebenszyklus alle Timerdefinitionen.
func (r *Runtime) clearTimers() {
	r.timersMu.Lock()
	for name, entry := range r.timers {
		r.stopTimerLocked(entry)
		entry.enabled.Store(false)
		delete(r.timers, name)
	}
	r.timersMu.Unlock()
}

// waitTimers wartet bis zum angegebenen Zeitfenster auf das Ende aller
// Timer-Rückrufe. Ein blockierter Rückruf darf das Herunterfahren nicht
// unbegrenzt aufhalten; in diesem Fall wird eine Warnung protokolliert.
func (r *Runtime) waitTimers(timeout time.Duration) {
	if timeout <= 0 {
		return
	}
	done := make(chan struct{})
	go func() {
		r.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(timeout):
		r.log.Warnf("Beendigung: Timer-Rückrufe nach %s nicht abgeschlossen", timeout)
	}
}

func (r *Runtime) runTimer(entry *timerEntry, interval time.Duration, oneShot bool, stop <-chan struct{}) {
	defer r.wg.Done()
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		select {
		case <-r.ctx.Done():
			return
		case <-stop:
			return
		case <-tick.C:
			if !entry.enabled.Load() || r.paused.Load() || r.stopping.Load() {
				continue
			}
			r.fireTimer(entry, stop)
			if oneShot {
				r.markTimerStopped(entry, stop)
				return
			}
		}
	}
}

// markTimerStopped beendet einen einmaligen Timer nach seiner Auslösung. Die
// Definition bleibt für ein späteres Restart erhalten. Eine inzwischen
// gestartete neue Generation wird nicht verändert.
func (r *Runtime) markTimerStopped(entry *timerEntry, stop <-chan struct{}) {
	r.timersMu.Lock()
	defer r.timersMu.Unlock()
	current, ok := r.timers[timerKey(entry.name)]
	if !ok || current != entry || entry.stop != stop {
		return
	}
	entry.enabled.Store(false)
	entry.running = false
}

// acquireTimerRun belegt den Ausführungsplatz eines Timers. Läuft bereits ein
// Rückruf desselben Namens, wartet der Aufruf, bis dieser beendet ist. Ein
// Stop oder das Dienstende bricht das Warten ab, damit das Herunterfahren
// nicht durch eine überholte Generation blockiert wird.
func (r *Runtime) acquireTimerRun(entry *timerEntry, stop <-chan struct{}) bool {
	var ctxDone <-chan struct{}
	if r.ctx != nil {
		ctxDone = r.ctx.Done()
	}
	select {
	case entry.run <- struct{}{}:
		return true
	case <-stop:
		return false
	case <-ctxDone:
		return false
	}
}

// acquireTimerSlot belegt einen Platz für einen laufenden Timer-Rückruf.
// Während des Wartens auf einen freien Platz bleibt der Timer abbrechbar,
// damit das Herunterfahren nicht durch timers.max_concurrent blockiert wird.
func (r *Runtime) acquireTimerSlot(stop <-chan struct{}) bool {
	if r.timerSlots == nil {
		return true
	}
	var ctxDone <-chan struct{}
	if r.ctx != nil {
		ctxDone = r.ctx.Done()
	}
	select {
	case r.timerSlots <- struct{}{}:
		return true
	case <-stop:
		return false
	case <-ctxDone:
		return false
	}
}

func (r *Runtime) releaseTimerSlot() {
	if r.timerSlots != nil {
		<-r.timerSlots
	}
}

// fireTimer ruft die Ereignisprozedur eines Timers auf. Jeder Rückruf läuft
// auf einer eigenen Caller-VM; der Ausführungs-Mutex wird nur an
// Blockierstellen und beim kooperativen Yield freigegeben. Fehler werden
// protokolliert, beenden aber nicht den Dienst.
//
// Vor dem Aufruf wird der Timer selbst belegt: Rückrufe desselben Namens
// laufen nie gleichzeitig, auch nicht nach einem Neustart. Danach wird ein
// Platz aus timers.max_concurrent belegt. Ist das Limit erreicht, wartet der
// Timer, bis ein anderer Rückruf endet oder der Dienst stoppt. Dadurch bleibt
// die Zahl gleichzeitig aktiver Rückrufe begrenzt, ohne dass ein einzelner
// langer Handler unbegrenzt viele weitere Rückrufe gleichzeitig startet.
func (r *Runtime) fireTimer(entry *timerEntry, stop <-chan struct{}) {
	if !r.acquireTimerRun(entry, stop) {
		return
	}
	defer func() { <-entry.run }()
	if !r.acquireTimerSlot(stop) {
		return
	}
	defer r.releaseTimerSlot()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stopping.Load() {
		return
	}
	proc := host.TimerProcName(entry.name)
	var args []value.Value
	if !r.vm.HasProc(proc) {
		if !r.vm.HasProc("OnTimer") {
			if !entry.warned.Swap(true) {
				r.log.Warnf("Timer '%s': weder %s noch OnTimer vorhanden", entry.name, proc)
			}
			return
		}
		proc = "OnTimer"
		args = []value.Value{value.StrVal(entry.name)}
	}
	caller := r.newCallVM()
	if caller == nil {
		return
	}
	if _, err := caller.CallProc(proc, args); err != nil {
		r.log.Errorf("Timer '%s' (%s): %v", entry.name, proc, err)
	}
}

// ---------- HTTP-API und gemeinsamer HTTP-Listener ----------

// APIStart aktiviert die programmatische HTTP-API. Erforderlichenfalls startet
// er den gemeinsamen HTTP-Listener; läuft dieser bereits für den
// Timer-Kalender, wird dieselbe Instanz genutzt und nur die API freigegeben.
func (r *Runtime) APIStart() error {
	if !r.cfg.API.Enabled {
		return r.failAPIStart(errors.New("HTTP-API ist in der Konfiguration deaktiviert (api.enabled)"))
	}
	if r.stopping.Load() {
		return r.failAPIStart(errors.New("Dienst wird beendet"))
	}
	r.apiMu.Lock()
	defer r.apiMu.Unlock()
	if r.api == nil {
		srv, err := r.newAPIServer()
		if err != nil {
			r.recordAPIFailureLocked(err)
			return err
		}
		r.api = srv
	}
	if r.apiActive.Load() {
		// Die API läuft bereits; das ist kein Initialisierungsfehler.
		r.clearAPIFailureLocked()
		return errors.New("HTTP-Server läuft bereits")
	}
	if !r.api.Started() {
		if err := r.api.Start(); err != nil {
			r.apiActive.Store(false)
			r.recordAPIFailureLocked(err)
			return err
		}
	}
	r.apiActive.Store(true)
	r.clearAPIFailureLocked()
	return nil
}

// failAPIStart protokolliert einen Startfehler, der vor dem Zugriff auf apiMu
// festgestellt wurde, und merkt ihn für Runtime.Start.
func (r *Runtime) failAPIStart(err error) error {
	r.apiMu.Lock()
	defer r.apiMu.Unlock()
	r.recordAPIFailureLocked(err)
	return err
}

// recordAPIFailureLocked merkt einen fehlgeschlagenen API-Start und
// protokolliert die Ursache. apiMu muss gehalten werden.
func (r *Runtime) recordAPIFailureLocked(err error) {
	r.apiFailed.Store(true)
	r.apiStartErr = err
	if r.log == nil {
		return
	}
	r.log.Errorf("HTTP-API konnte nicht gestartet werden: %v", err)
	// Beim Dienststart meldet der Aufrufer genau einen Startfehler
	// (EventServiceStartFailed) mit dieser Ursache. Nur im laufenden
	// Betrieb entsteht zusätzlich ein eigenes Ereignis.
	if r.started.Load() {
		r.log.EventAPIStartFailed(err)
	}
}

// clearAPIFailureLocked setzt den Fehlerzustand zurück. apiMu muss gehalten
// werden.
func (r *Runtime) clearAPIFailureLocked() {
	r.apiFailed.Store(false)
	r.apiStartErr = nil
}

// apiStartFailure liefert den Zustand des letzten API-Startversuchs. Die
// Ursache wird vor einer Bereinigung durch stopAPI gelesen.
func (r *Runtime) apiStartFailure() (bool, error) {
	r.apiMu.Lock()
	defer r.apiMu.Unlock()
	return r.apiFailed.Load(), r.apiStartErr
}

// APIStop beendet die Freigabe der API-Routen. Läuft der gemeinsame Listener
// ausschließlich für den Timer-Kalender weiter, bleibt er bestehen; andernfalls
// wird er gestoppt.
func (r *Runtime) APIStop() error {
	return r.stopAPI(5 * time.Second)
}

func (r *Runtime) stopAPI(timeout time.Duration) error {
	r.apiMu.Lock()
	r.apiActive.Store(false)
	if r.cfg.Calendar.Enabled {
		// Der gemeinsame Listener bleibt für den Timer-Kalender aktiv.
		r.clearAPIFailureLocked()
		r.apiMu.Unlock()
		return nil
	}
	srv := r.api
	if srv == nil || !srv.Started() {
		// Ein Stop im nicht gestarteten Zustand darf keinen veralteten
		// Startfehler für spätere Startzyklen hinterlassen.
		r.clearAPIFailureLocked()
		r.apiMu.Unlock()
		return nil
	}
	r.apiMu.Unlock()
	if timeout <= 0 {
		timeout = time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	err := srv.Stop(ctx)
	if err == nil {
		r.apiMu.Lock()
		r.clearAPIFailureLocked()
		r.apiMu.Unlock()
	}
	return err
}

// stopHTTP beendet den gemeinsamen HTTP-Listener unabhängig davon, welche
// Funktion ihn gestartet hat. Er wird beim Herunterfahren und bei der
// Fehlerbereinigung eines fehlgeschlagenen Dienststarts verwendet.
func (r *Runtime) stopHTTP(timeout time.Duration) error {
	r.apiMu.Lock()
	r.apiActive.Store(false)
	srv := r.api
	if srv == nil || !srv.Started() {
		r.clearAPIFailureLocked()
		r.apiMu.Unlock()
		return nil
	}
	r.apiMu.Unlock()
	if timeout <= 0 {
		timeout = time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	err := srv.Stop(ctx)
	if err == nil {
		r.apiMu.Lock()
		r.clearAPIFailureLocked()
		r.apiMu.Unlock()
	}
	return err
}

// startCalendarHTTP stellt sicher, dass der gemeinsame HTTP-Listener für den
// aktivierten Timer-Kalender läuft. Die API-Routen bleiben dabei deaktiviert,
// bis die VBB api.Start() aufruft. Ein bereits laufender Listener wird nicht
// ein zweites Mal gestartet.
func (r *Runtime) startCalendarHTTP() error {
	if !r.cfg.Calendar.Enabled {
		return nil
	}
	if r.stopping.Load() {
		return errors.New("Dienst wird beendet")
	}
	r.apiMu.Lock()
	defer r.apiMu.Unlock()
	if r.api == nil {
		srv, err := r.newAPIServer()
		if err != nil {
			if r.log != nil {
				r.log.Errorf("Timer-Kalender konnte nicht gestartet werden: %v", err)
			}
			return err
		}
		r.api = srv
	}
	if r.api.Started() {
		return nil
	}
	if err := r.api.Start(); err != nil {
		if r.log != nil {
			r.log.Errorf("Timer-Kalender konnte nicht gestartet werden: %v", err)
		}
		return err
	}
	return nil
}

// APIRoute registriert einen Endpunkt.
func (r *Runtime) APIRoute(method, path, handler string, requireAuth bool) error {
	if !r.cfg.API.Enabled {
		return errors.New("HTTP-API ist in der Konfiguration deaktiviert (api.enabled)")
	}
	r.apiMu.Lock()
	defer r.apiMu.Unlock()
	if r.api == nil {
		srv, err := r.newAPIServer()
		if err != nil {
			return err
		}
		r.api = srv
	}
	return r.api.Route(method, path, handler, requireAuth)
}

// ServiceControlAllowed prüft die Dienststeuerung aus der Konfiguration
// (system_services.allowed). Die Prüfung erfolgt unabhängig vom Aufrufweg und
// gilt damit auch für direkte Aufrufe aus der VBB. Dienstnamen werden ohne
// Beachtung der Groß-/Kleinschreibung verglichen. Jede Verweigerung wird
// protokolliert.
func (r *Runtime) ServiceControlAllowed(action, name string) error {
	err := r.serviceControlAllowed(action, name)
	if err != nil && r.log != nil {
		r.log.Warnf("Dienststeuerung verweigert: %v", err)
	}
	return err
}

// serviceControlAllowed enthält die eigentliche Prüfung. Fehlt die
// Freigabeliste, wird jede Aktion verweigert; es gibt keinen Schalter, der
// fehlende Angaben als uneingeschränkte Erlaubnis interpretiert.
func (r *Runtime) serviceControlAllowed(action, name string) error {
	if r.cfg == nil || r.cfg.SystemServices == nil {
		return errors.New("Dienststeuerung ist nicht freigegeben (system_services.allowed fehlt in der Konfiguration)")
	}
	action = strings.ToLower(strings.TrimSpace(action))
	switch action {
	case "start", "stop", "restart":
	default:
		return fmt.Errorf("unbekannte Dienstaktion %q", action)
	}
	name = strings.TrimSpace(name)
	actions, ok := r.cfg.SystemServices.AllowedActions(name)
	if !ok {
		return fmt.Errorf("Dienst %q ist nicht freigegeben (system_services.allowed)", name)
	}
	for _, allowed := range actions {
		if strings.EqualFold(strings.TrimSpace(allowed), action) {
			return nil
		}
	}
	return fmt.Errorf("Aktion %q ist für Dienst %q nicht freigegeben", action, name)
}

// LogServiceControlError protokolliert einen Ausführungsfehler einer zuvor
// freigegebenen Dienstaktion.
func (r *Runtime) LogServiceControlError(action, name string, err error) {
	if err == nil || r.log == nil {
		return
	}
	r.log.Errorf("Dienstaktion %q für Dienst %q fehlgeschlagen: %v",
		strings.ToLower(strings.TrimSpace(action)), name, err)
}

func (r *Runtime) newAPIServer() (APIServer, error) {
	factory := getAPIFactory()
	if factory == nil {
		return nil, ErrAPIUnavailable
	}
	// Ein direkt gesetzter Legacy-Schlüssel (api.api_key) aktiviert die
	// Prüfung ebenfalls, damit eine bestehende Konfiguration nicht
	// ungeschützt weiterläuft.
	authEnabled := r.cfg.API.Authentication.Enabled || r.cfg.EffectiveAPIKey() != ""
	srv := factory(APIServerConfig{
		Bind:            r.cfg.EffectiveHTTPBind(),
		APIKey:          r.cfg.EffectiveAPIKey(),
		AuthEnabled:     authEnabled,
		TLSCert:         r.cfg.API.TLSCert,
		TLSKey:          r.cfg.API.TLSKey,
		AllowedMethods:  r.cfg.API.AllowedMethods,
		MaxBodyBytes:    r.cfg.API.MaxBodyBytes,
		AccessCheck:     r.apiAccessAllowed,
		ReadAllowed:     r.cfg.API.Permissions.Read,
		ServiceName:     r.serviceName(),
		StartedAt:       r.startedAt(),
		HealthCheck:     r.apiHealth,
		TimerCalendar:   r.timerCalendarSnapshot,
		CalendarEnabled: r.cfg.Calendar.Enabled,
		APIActive:       func() bool { return r.apiActive.Load() },
		Handler:         r.handleAPI,
	}, r.log)
	if srv == nil {
		return nil, errors.New("API-Server konnte nicht erzeugt werden")
	}
	return srv, nil
}

// startedAt liefert den gespeicherten Dienststartzeitpunkt.
func (r *Runtime) startedAt() time.Time {
	n := r.startedAtNano.Load()
	if n == 0 {
		return time.Time{}
	}
	return time.Unix(0, n)
}

// apiHealth liefert den Betriebszustand für den internen Standard-Healthcheck.
// Der Standard ist bewusst schlank und prüft keine externen Abhängigkeiten.
func (r *Runtime) apiHealth() (bool, string) {
	if r.stopping.Load() {
		return false, "Dienst wird beendet"
	}
	if !r.started.Load() {
		return false, "Dienst ist nicht betriebsbereit"
	}
	return true, ""
}

// apiAccessAllowed ruft die optionale VBX-Funktion OnAccess(ip) auf. Fehlt
// die Funktion, ist jede IP zugelassen. Ein Fehler in OnAccess gilt als
// Ablehnung; die Anfrage wird dann mit 403 beantwortet.
func (r *Runtime) apiAccessAllowed(ip string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.vm == nil || !r.vm.HasProc("OnAccess") {
		return true
	}
	res, err := r.vm.CallProc("OnAccess", []value.Value{value.StrVal(ip)})
	if err != nil {
		r.log.Errorf("OnAccess(%s): %v", ip, err)
		return false
	}
	return value.ToBool(res)
}

// SetAPIResponse merkt eine Antwort für den laufenden API-Aufruf vor.
func (r *Runtime) SetAPIResponse(resp host.APIResponse) {
	r.pendingMu.Lock()
	r.apiPending = &resp
	r.pendingMu.Unlock()
}

// handleAPI führt die Handler-Prozedur aus und wandelt das Ergebnis in eine
// HTTP-Antwort um.
func (r *Runtime) handleAPI(req host.APIRequest, proc string) host.APIResponse {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stopping.Load() {
		return host.APIResponse{Status: 503, Body: "Dienst wird beendet"}
	}
	r.pendingMu.Lock()
	r.apiPending = nil
	r.pendingMu.Unlock()

	if !r.vm.HasProc(proc) {
		r.log.Errorf("API-Handler '%s' nicht gefunden", proc)
		return host.APIResponse{Status: 500, Body: "Handler nicht gefunden"}
	}
	res, err := r.vm.CallProc(proc, []value.Value{apiRequestValue(req)})
	if err != nil {
		r.log.Errorf("API-Handler '%s': %v", proc, err)
		return host.APIResponse{Status: 500, Body: "interner Fehler"}
	}

	r.pendingMu.Lock()
	pending := r.apiPending
	r.pendingMu.Unlock()
	if pending != nil {
		return *pending
	}
	return responseFromValue(res)
}

func apiRequestValue(req host.APIRequest) value.Value {
	headers := make(map[string]value.Value, len(req.Headers))
	for k, v := range req.Headers {
		headers[k] = value.StrVal(v)
	}
	params := make(map[string]value.Value, len(req.Params))
	for k, v := range req.Params {
		params[k] = value.StrVal(v)
	}
	m := map[string]value.Value{
		"method":  value.StrVal(req.Method),
		"path":    value.StrVal(req.Path),
		"query":   value.StrVal(req.Query),
		"remote":  value.StrVal(req.RemoteAddr),
		"body":    value.StrVal(req.Body),
		"headers": {Kind: value.KindMap, Map: headers},
		"params":  {Kind: value.KindMap, Map: params},
	}
	if req.Body != "" && isJSON(req.Headers) {
		var parsed any
		if err := json.Unmarshal([]byte(req.Body), &parsed); err == nil {
			m["json"] = jsonToValue(parsed)
		}
	}
	return value.Value{Kind: value.KindMap, Map: m}
}

func isJSON(headers map[string]string) bool {
	for k, v := range headers {
		if strings.EqualFold(k, "Content-Type") {
			return strings.Contains(strings.ToLower(v), "json")
		}
	}
	return false
}

func responseFromValue(v value.Value) host.APIResponse {
	switch v.Kind {
	case value.KindMap:
		resp := host.APIResponse{Status: 200, Headers: map[string]string{}}
		if s, ok := v.Map["status"]; ok {
			if n := int(value.ToFloatSafe([]value.Value{s}, 0)); n >= 100 && n <= 599 {
				resp.Status = n
			}
		}
		if hs, ok := v.Map["headers"]; ok && hs.Kind == value.KindMap {
			for k, hv := range hs.Map {
				resp.Headers[k] = value.ToString(hv)
			}
		}
		if ct, ok := v.Map["contentType"]; ok {
			resp.Headers["Content-Type"] = value.ToString(ct)
		}
		body, ok := v.Map["body"]
		if !ok {
			return resp
		}
		if body.Kind == value.KindMap || body.Kind == value.KindArr || body.Kind == value.KindArr2D {
			if data, err := json.Marshal(valueToAny(body)); err == nil {
				resp.Body = string(data)
				if resp.Headers["Content-Type"] == "" {
					resp.Headers["Content-Type"] = "application/json; charset=utf-8"
				}
				return resp
			}
		}
		resp.Body = value.ToString(body)
		if resp.Headers["Content-Type"] == "" {
			resp.Headers["Content-Type"] = "text/plain; charset=utf-8"
		}
		return resp

	case value.KindError:
		return host.APIResponse{Status: 500, Body: v.Str, Headers: map[string]string{"Content-Type": "text/plain; charset=utf-8"}}

	case value.KindNull, value.KindNil:
		return host.APIResponse{Status: 204, Headers: map[string]string{}}

	default:
		return host.APIResponse{
			Status:  200,
			Body:    value.ToString(v),
			Headers: map[string]string{"Content-Type": "text/plain; charset=utf-8"},
		}
	}
}

func jsonToValue(v any) value.Value {
	switch t := v.(type) {
	case nil:
		return value.NullVal()
	case bool:
		return value.BoolVal(t)
	case float64:
		return value.NumVal(t)
	case string:
		return value.StrVal(t)
	case []any:
		arr := make([]value.Value, len(t))
		for i, e := range t {
			arr[i] = jsonToValue(e)
		}
		return value.Value{Kind: value.KindArr, Arr: arr}
	case map[string]any:
		m := make(map[string]value.Value, len(t))
		for k, e := range t {
			m[k] = jsonToValue(e)
		}
		return value.Value{Kind: value.KindMap, Map: m}
	default:
		return value.StrVal(fmt.Sprint(t))
	}
}

func valueToAny(v value.Value) any {
	switch v.Kind {
	case value.KindNum:
		return v.Num
	case value.KindStr:
		return v.Str
	case value.KindBool:
		return v.Bool
	case value.KindNull, value.KindNil:
		return nil
	case value.KindArr:
		arr := make([]any, len(v.Arr))
		for i, e := range v.Arr {
			arr[i] = valueToAny(e)
		}
		return arr
	case value.KindArr2D:
		rows := make([]any, len(v.Arr2D))
		for i, row := range v.Arr2D {
			cols := make([]any, len(row))
			for j, e := range row {
				cols[j] = valueToAny(e)
			}
			rows[i] = cols
		}
		return rows
	case value.KindMap:
		m := make(map[string]any, len(v.Map))
		for k, e := range v.Map {
			m[k] = valueToAny(e)
		}
		return m
	default:
		return value.ToString(v)
	}
}
