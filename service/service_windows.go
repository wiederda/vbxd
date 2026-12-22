//go:build windows

package service

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"

	"vbxd"
	"vbxd/logging"
)

// Install registriert den Dienst beim Windows-Dienstmanager.
func Install(cfg *vbxd.Config, configPath string, opts InstallOptions) error {
	startType, err := NormalizeStartType(opts.StartType)
	if err != nil {
		return err
	}
	exe, err := executable(opts)
	if err != nil {
		return err
	}
	env, err := ServiceEnvironment()
	if err != nil {
		return err
	}

	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("Dienstmanager: %w", err)
	}
	defer m.Disconnect()

	if existing, err := m.OpenService(cfg.Name); err == nil {
		existing.Close()
		return fmt.Errorf("Dienst '%s' existiert bereits", cfg.Name)
	}

	mcfg := mgr.Config{
		DisplayName:      cfg.DisplayName,
		Description:      cfg.Description,
		StartType:        mgr.StartAutomatic,
		ServiceStartName: serviceAccountName(cfg.Service.Account),
	}
	switch startType {
	case "manual":
		mcfg.StartType = mgr.StartManual
	case "disabled":
		mcfg.StartType = mgr.StartDisabled
	case "delayed":
		mcfg.StartType = mgr.StartAutomatic
		mcfg.DelayedAutoStart = true
	}
	if mcfg.DisplayName == "" {
		mcfg.DisplayName = cfg.Name
	}

	// Die Binary startet sich selbst im Dienstmodus. Der vollständige Pfad
	// der JSON-Konfiguration wird in der Dienstkommandozeile hinterlegt,
	// damit Windows den Dienst unabhängig vom Arbeitsverzeichnis starten
	// kann. Die JSON-Datei wird dabei nicht kopiert oder verändert.
	s, err := m.CreateService(cfg.Name, exe, mcfg, "--service", cfg.Name, configPath)
	if err != nil {
		return fmt.Errorf("Dienst anlegen: %w", err)
	}
	defer s.Close()

	// Ein Windows-Dienst erbt die Umgebung der Installationsshell nicht.
	// Die Variablen, die auch VBXR auswertet (Plugins, FFmpeg), werden
	// deshalb am Dienstschlüssel hinterlegt. Der Dienstmanager übergibt sie
	// beim Start an den Prozess; bei einem Fehler wird der Dienst wieder
	// entfernt, damit keine unvollständige Installation zurückbleibt.
	if err := setServiceEnvironment(cfg.Name, env); err != nil {
		_ = s.Delete()
		return err
	}

	// Ereignisquelle für das Windows-Ereignisprotokoll. Alle VBX-Dienste
	// verwenden dieselbe Quelle 'VBX'; sie wird zentral und idempotent
	// registriert. Schlägt die Registrierung fehl, bleibt der Dienst über
	// Logdatei/Konsole nutzbar.
	if err := logging.EnsureEventSource(); err != nil {
		fmt.Printf("Hinweis: Ereignisquelle '%s' konnte nicht registriert werden: %v\n", logging.EventSource, err)
	}
	return nil
}

// serviceAccountName übersetzt die Installationsvorgabe in den von Windows
// erwarteten Kontonamen. Für LocalSystem bleibt das Feld leer (Standard).
// Passwörter werden bewusst nicht aus der JSON übernommen.
func serviceAccountName(account string) string {
	switch strings.ToLower(strings.TrimSpace(account)) {
	case "", "localsystem", "system", `nt authority\system`:
		return ""
	case "localservice", `nt authority\localservice`:
		return `NT AUTHORITY\LocalService`
	case "networkservice", `nt authority\networkservice`:
		return `NT AUTHORITY\NetworkService`
	default:
		return strings.TrimSpace(account)
	}
}

// setServiceEnvironment hinterlegt die Zuweisungen als Umgebung des Dienstes.
// Windows speichert sie als REG_MULTI_SZ im Dienstschlüssel und übergibt sie
// beim Start an den Dienstprozess. Systemweite Variablen bleiben zusätzlich
// wirksam; bei gleichem Namen hat der Dienstwert Vorrang.
func setServiceEnvironment(name string, values []string) error {
	if len(values) == 0 {
		return nil
	}
	key, _, err := registry.CreateKey(
		registry.LOCAL_MACHINE,
		`SYSTEM\CurrentControlSet\Services\`+name,
		registry.SET_VALUE,
	)
	if err != nil {
		return fmt.Errorf("Dienstumgebung: Dienstschlüssel öffnen: %w", err)
	}
	defer key.Close()
	if err := key.SetStringsValue("Environment", values); err != nil {
		return fmt.Errorf("Dienstumgebung schreiben: %w", err)
	}
	return nil
}

// Uninstall stoppt und entfernt den Dienst. Zum Löschen wird derselbe
// Aufrufablauf wie bei "sc delete" verwendet: Dienst mit DELETE-Recht öffnen,
// DeleteService aufrufen und alle Handles schließen, bevor der Löschstatus
// geprüft wird.
func Uninstall(name string) error {
	if err := stopServiceForUninstall(name); err != nil {
		// Ein bereits zum Löschen markierter Dienst lässt sich nicht mehr
		// öffnen oder stoppen. In diesem Fall nur das Ende der ausstehenden
		// Löschung abwarten.
		if !errors.Is(err, windows.ERROR_SERVICE_MARKED_FOR_DELETE) {
			return err
		}
	} else if err := deleteService(name); err != nil && !errors.Is(err, windows.ERROR_SERVICE_MARKED_FOR_DELETE) {
		return err
	}
	if err := waitServiceDeleted(name, 10*time.Second); err != nil {
		return err
	}

	// Die Ereignisquelle wird von allen VBX-Diensten gemeinsam genutzt und
	// deshalb erst entfernt, wenn kein VBX-Dienst mehr installiert ist.
	if m, err := mgr.Connect(); err == nil {
		removeEventSourceIfUnused(m)
		_ = m.Disconnect()
	}
	return nil
}

// stopServiceForUninstall stoppt den Dienst und wartet auf den Zustand
// Stopped. Die dabei verwendeten Handles werden vor dem Löschen geschlossen.
func stopServiceForUninstall(name string) error {
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("Dienstmanager: %w", err)
	}
	defer m.Disconnect()

	s, err := m.OpenService(name)
	if err != nil {
		return fmt.Errorf("Dienst '%s': %w", name, err)
	}
	defer s.Close()

	status, err := s.Query()
	if err != nil {
		return err
	}
	if status.State != svc.Stopped {
		_, _ = s.Control(svc.Stop)
		if err := waitState(s, svc.Stopped, 15*time.Second); err != nil {
			return err
		}
	}
	return nil
}

// deleteService öffnet den Dienst nur mit DELETE-Recht, ruft DeleteService
// auf und schließt Dienst- und Dienstmanager-Handle sofort wieder.
func deleteService(name string) error {
	scm, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return fmt.Errorf("Dienstmanager: %w", err)
	}
	defer windows.CloseServiceHandle(scm)

	ptr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return err
	}
	h, err := windows.OpenService(scm, ptr, windows.DELETE)
	if err != nil {
		return fmt.Errorf("Dienst '%s': %w", name, err)
	}
	if err := windows.DeleteService(h); err != nil {
		windows.CloseServiceHandle(h)
		return fmt.Errorf("Dienst löschen: %w", err)
	}
	if err := windows.CloseServiceHandle(h); err != nil {
		return fmt.Errorf("Dienst-Handle schließen: %w", err)
	}
	return nil
}

// waitServiceDeleted wartet, bis der Dienst nicht mehr im Dienstmanager
// vorhanden ist. Solange der Dienst nur zum Löschen markiert ist, halten
// andere Prozesse (z. B. eine geöffnete Dienste-Konsole) noch Handles.
func waitServiceDeleted(name string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		scm, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
		if err != nil {
			return fmt.Errorf("Dienstmanager: %w", err)
		}
		ptr, err := windows.UTF16PtrFromString(name)
		if err != nil {
			windows.CloseServiceHandle(scm)
			return err
		}
		h, openErr := windows.OpenService(scm, ptr, windows.SERVICE_QUERY_STATUS)
		if openErr == nil {
			_ = windows.CloseServiceHandle(h)
		}
		_ = windows.CloseServiceHandle(scm)

		if openErr == nil {
			// Der Dienst ist noch vorhanden.
		} else if errors.Is(openErr, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
			return nil
		} else if !errors.Is(openErr, windows.ERROR_SERVICE_MARKED_FOR_DELETE) {
			return fmt.Errorf("Löschstatus von '%s' prüfen: %w", name, openErr)
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("Dienst '%s' ist noch vorhanden (möglicherweise zum Löschen markiert); offene Dienste-Konsolen oder andere Programme schließen; Windows entfernt den Dienst, sobald alle Handles geschlossen sind", name)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// removeEventSourceIfUnused entfernt die gemeinsame Ereignisquelle nur, wenn
// kein weiterer Dienst mehr auf die vbxd-Binary verweist.
func removeEventSourceIfUnused(m *mgr.Mgr) {
	names, err := m.ListServices()
	if err != nil {
		return
	}
	for _, name := range names {
		s, err := m.OpenService(name)
		if err != nil {
			continue
		}
		cfg, err := s.Config()
		s.Close()
		if err != nil {
			continue
		}
		if strings.Contains(strings.ToLower(cfg.BinaryPathName), "vbxd") {
			return
		}
	}
	_ = logging.RemoveEventSource()
}

// Start startet den Dienst und wartet auf den Zustand Running.
func Start(name string) error {
	s, m, err := open(name)
	if err != nil {
		return err
	}
	defer m.Disconnect()
	defer s.Close()

	state, err := s.Query()
	if err != nil {
		return fmt.Errorf("Dienst '%s': Zustand nicht abrufbar: %w", name, err)
	}
	if state.State == svc.Running {
		// Der Dienst läuft bereits; ein Neustart ist nicht erforderlich.
		return nil
	}

	if err := s.Start(); err != nil {
		return fmt.Errorf("Dienst starten: %w", err)
	}
	return waitState(s, svc.Running, 30*time.Second)
}

// Stop stoppt den Dienst und wartet auf den Zustand Stopped.
func Stop(name string) error {
	s, m, err := open(name)
	if err != nil {
		return err
	}
	defer m.Disconnect()
	defer s.Close()
	_, _ = s.Control(svc.Stop)
	return waitState(s, svc.Stopped, 30*time.Second)
}

// Pause pausiert den Dienst.
func Pause(name string) error {
	s, m, err := open(name)
	if err != nil {
		return err
	}
	defer m.Disconnect()
	defer s.Close()
	if _, err := s.Control(svc.Pause); err != nil {
		return fmt.Errorf("Dienst pausieren: %w", err)
	}
	return waitState(s, svc.Paused, 15*time.Second)
}

// Continue setzt den Dienst fort.
func Continue(name string) error {
	s, m, err := open(name)
	if err != nil {
		return err
	}
	defer m.Disconnect()
	defer s.Close()
	if _, err := s.Control(svc.Continue); err != nil {
		return fmt.Errorf("Dienst fortsetzen: %w", err)
	}
	return waitState(s, svc.Running, 15*time.Second)
}

// Status liefert den Zustand des Dienstes als Text.
func Status(name string) (string, error) {
	s, m, err := open(name)
	if err != nil {
		// Ohne Administratorrechte verweigert mgr.Connect den Zugriff.
		// Die reine Statusabfrage ist auch mit eingeschränkten Rechten
		// möglich, deshalb dieser Fallback.
		if state, qerr := queryStatus(name); qerr == nil {
			return state, nil
		} else if errors.Is(qerr, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
			return "", fmt.Errorf("Dienst '%s' existiert nicht", name)
		}
		return "", err
	}
	defer m.Disconnect()
	defer s.Close()
	st, err := s.Query()
	if err != nil {
		return "", err
	}
	return stateString(st.State), nil
}

// queryStatus liest den Dienstzustand mit nur LESEN-Rechten.
func queryStatus(name string) (string, error) {
	scm, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return "", err
	}
	defer windows.CloseServiceHandle(scm)
	ptr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return "", err
	}
	h, err := windows.OpenService(scm, ptr, windows.SERVICE_QUERY_STATUS)
	if err != nil {
		return "", err
	}
	defer windows.CloseServiceHandle(h)
	var st windows.SERVICE_STATUS
	if err := windows.QueryServiceStatus(h, &st); err != nil {
		return "", err
	}
	return stateString(svc.State(st.CurrentState)), nil
}

func open(name string) (*mgr.Service, *mgr.Mgr, error) {
	m, err := mgr.Connect()
	if err != nil {
		return nil, nil, fmt.Errorf("Dienstmanager: %w", err)
	}
	s, err := m.OpenService(name)
	if err != nil {
		m.Disconnect()
		return nil, nil, fmt.Errorf("Dienst '%s': %w", name, err)
	}
	return s, m, nil
}

func waitState(s *mgr.Service, want svc.State, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		st, err := s.Query()
		if err != nil {
			return err
		}
		if st.State == want {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return fmt.Errorf("Dienst hat den Zustand %s nicht innerhalb von %s erreicht", stateString(want), timeout)
}

func stateString(st svc.State) string {
	switch st {
	case svc.Stopped:
		return "Stopped"
	case svc.StartPending:
		return "StartPending"
	case svc.StopPending:
		return "StopPending"
	case svc.Running:
		return "Running"
	case svc.ContinuePending:
		return "ContinuePending"
	case svc.PausePending:
		return "PausePending"
	case svc.Paused:
		return "Paused"
	default:
		return "Unknown"
	}
}

// serviceLogger ist die Protokollschnittstelle des Diensthandlers. Sie wird
// nur intern verwendet und erlaubt automatisierte Tests ohne Datei-Log.
type serviceLogger interface {
	failGuardLogger
	EventServiceStartFailed(error)
	EventRuntimeFatalError(error)
}

// serviceRuntime ist die vom Diensthandler benötigte Runtime-Schnittstelle.
type serviceRuntime interface {
	Start(context.Context) error
	Shutdown(context.Context, string) error
	Pause() error
	Continue() error
}

// windowsServiceDeps bündelt die Startabhängigkeiten des Windows-Dienstes.
// Der Produktivpfad verwendet die echten Funktionen; Tests injizieren
// kontrollierte Fehler, Panics und einen aufzeichnenden Fehlstartschutz.
type windowsServiceDeps struct {
	isWindowsService  func() (bool, error)
	resolveConfigPath func(name, configPath string) (string, error)
	startup           func(configPath string) (*vbxd.Config, *logging.Logger, error)
	prepareAPIKey     func(cfg *vbxd.Config, log *logging.Logger) (bool, error)
	newRuntime        func(cfg *vbxd.Config, log *logging.Logger) (serviceRuntime, error)
	runService        func(name string, handler svc.Handler) error
	guard             failGuardOps
	fallbackLogger    func(name, configPath string) *logging.Logger
}

func defaultWindowsServiceDeps() windowsServiceDeps {
	return windowsServiceDeps{
		isWindowsService:  svc.IsWindowsService,
		resolveConfigPath: resolveConfigPath,
		startup:           vbxd.Startup,
		prepareAPIKey:     vbxd.PrepareAPIKey,
		newRuntime: func(cfg *vbxd.Config, log *logging.Logger) (serviceRuntime, error) {
			return vbxd.NewRuntime(cfg, log)
		},
		runService: svc.Run,
		guard: &failGuard{
			store: registryFailGuardStore{},
			scm:   windowsFailGuardSCM{},
		},
		fallbackLogger: emergencyLogger,
	}
}

// emergencyLogger stellt einen Logger bereit, falls ein Panic auftritt, bevor
// vbxd.Startup einen regulären Logger geliefert hat.
func emergencyLogger(name, configPath string) *logging.Logger {
	service := strings.TrimSpace(name)
	if service == "" && strings.TrimSpace(configPath) != "" {
		base := filepath.Base(configPath)
		service = strings.TrimSuffix(base, filepath.Ext(base))
	}
	if service == "" {
		service = "vbxd"
	}
	var b strings.Builder
	for _, r := range service {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	fileBase := strings.Trim(b.String(), "_")
	if fileBase == "" {
		fileBase = "vbxd"
	}
	log, err := logging.New(logging.Options{
		Level:   "info",
		File:    filepath.Join(vbxd.Home(), "logs", fileBase+".log"),
		Service: service,
	})
	if err != nil {
		return nil
	}
	return log
}

// Run wird vom Windows-Dienstmanager gestartet.
func Run(name, configPath string) error {
	return runWindowsService(name, configPath, defaultWindowsServiceDeps())
}

func runWindowsService(name, configPath string, deps windowsServiceDeps) (retErr error) {
	isSvc, err := deps.isWindowsService()
	if err != nil {
		return err
	}
	if !isSvc {
		return errors.New("VBXD kann nur als Windows-Dienst gestartet werden; Dienstprogramme werden mit 'vbxd service install' installiert und über den Dienstmanager gestartet")
	}

	recorder := newStartRecorder(deps.guard, name)
	var log *logging.Logger

	// Der Panic-Schutz umfasst den gesamten Startpfad einschließlich
	// Konfiguration, Logging, Schlüsselvorbereitung, Runtime-Erzeugung und
	// Dienststart. Er protokolliert wie bisher als schwerwiegenden
	// Laufzeitfehler, zählt den Fehlstart und beendet den Start kontrolliert.
	defer func() {
		if rec := recover(); rec != nil {
			panicErr := fmt.Errorf("Panic: %v", rec)
			logger := log
			ownsLogger := false
			if logger == nil && deps.fallbackLogger != nil {
				logger = deps.fallbackLogger(name, configPath)
				ownsLogger = true
			}
			if logger != nil {
				logger.Criticalf("Dienst '%s': %v", name, panicErr)
				logger.EventRuntimeFatalError(panicErr)
			}
			recorder.failure(logger)
			if ownsLogger && logger != nil {
				_ = logger.Close()
			}
			retErr = panicErr
		}
		if log != nil {
			_ = log.Close()
		}
	}()

	path, err := deps.resolveConfigPath(name, configPath)
	if err != nil {
		logger := log
		ownsLogger := false
		if logger == nil && deps.fallbackLogger != nil {
			logger = deps.fallbackLogger(name, configPath)
			ownsLogger = true
		}
		if logger != nil {
			logger.Criticalf("Dienst '%s': %v", name, err)
			logger.EventServiceStartFailed(err)
		}
		recorder.failure(logger)
		if ownsLogger && logger != nil {
			_ = logger.Close()
		}
		return err
	}
	// Die Konfiguration wird so früh wie möglich geladen und protokolliert,
	// damit auch Fehler vor der Runtime in der Logdatei und im
	// Ereignisprotokoll erscheinen.
	cfg, startupLog, startupErr := deps.startup(path)
	log = startupLog
	if startupErr != nil {
		recorder.failure(log)
		return startupErr
	}
	configPath = path

	initialized, err := deps.prepareAPIKey(cfg, log)
	if err != nil {
		log.Criticalf("Dienst '%s': API-Schlüssel: %v", name, err)
		log.EventServiceStartFailed(err)
		recorder.failure(log)
		return err
	}
	if initialized {
		log.Infof("API-Schlüsselinitialisierung für '%s' abgeschlossen; Programm wird nicht ausgeführt.", name)
		if err := deps.runService(name, &setupHandler{}); err != nil {
			log.Criticalf("Dienst '%s': Dienststart fehlgeschlagen: %v", name, err)
			log.EventServiceStartFailed(err)
			recorder.failure(log)
			return err
		}
		recorder.success(log)
		return nil
	}

	rt, err := deps.newRuntime(cfg, log)
	if err != nil {
		log.Criticalf("Dienst '%s': %v", name, err)
		log.EventServiceStartFailed(err)
		recorder.failure(log)
		return err
	}
	log.Infof("Dienst '%s' wird über den Dienstmanager gestartet (%s)", name, configPath)
	h := &handler{rt: rt, cfg: cfg, log: log, recorder: recorder}
	if err := deps.runService(name, h); err != nil {
		log.Criticalf("Dienst '%s': Dienststart fehlgeschlagen: %v", name, err)
		log.EventServiceStartFailed(err)
		recorder.failure(log)
		return err
	}
	return nil
}

// setupHandler meldet dem Dienstmanager einen erfolgreich abgeschlossenen
// Einrichtungslauf, ohne die VBB-Datei auszuführen.
type setupHandler struct{}

func (*setupHandler) Execute(_ []string, _ <-chan svc.ChangeRequest, changes chan<- svc.Status) (bool, uint32) {
	changes <- svc.Status{State: svc.StartPending}
	changes <- svc.Status{State: svc.Stopped}
	return false, 0
}

type handler struct {
	rt       serviceRuntime
	cfg      *vbxd.Config
	log      serviceLogger
	recorder *startRecorder
}

func (h *handler) Execute(_ []string, r <-chan svc.ChangeRequest, changes chan<- svc.Status) (svcSpecific bool, code uint32) {
	// Ein Panic im Dienstbetrieb wird als schwerwiegender Laufzeitfehler
	// protokolliert und beendet den Dienst kontrolliert, statt den Prozess
	// unkontrolliert abzubrechen. Ein Panic während des Starts zählt
	// zusätzlich als Fehlstart; nach erfolgreichem Start ist der Zähler
	// bereits zurückgesetzt und der Recorder ignoriert den Panic.
	defer func() {
		if rec := recover(); rec != nil {
			err := fmt.Errorf("Panic: %v", rec)
			h.log.Criticalf("Dienst '%s': %v", h.cfg.Name, err)
			h.log.EventRuntimeFatalError(err)
			if h.recorder != nil {
				h.recorder.failure(h.log)
			}
			svcSpecific, code = false, 1
		}
	}()

	const accepted = svc.AcceptStop | svc.AcceptShutdown | svc.AcceptPauseAndContinue
	changes <- svc.Status{State: svc.StartPending}

	if err := h.rt.Start(context.Background()); err != nil {
		h.log.Criticalf("Dienststart fehlgeschlagen: %v", err)
		h.log.EventServiceStartFailed(err)
		if h.recorder != nil {
			h.recorder.failure(h.log)
		}
		changes <- svc.Status{State: svc.Stopped}
		return false, 1
	}
	if h.recorder != nil {
		h.recorder.success(h.log)
	}
	changes <- svc.Status{State: svc.Running, Accepts: accepted}
	current := svc.Status{State: svc.Running, Accepts: accepted}

	for req := range r {
		switch req.Cmd {
		case svc.Interrogate:
			changes <- current
		case svc.Stop, svc.Shutdown:
			changes <- svc.Status{State: svc.StopPending}
			reason := vbxd.ReasonStop
			if req.Cmd == svc.Shutdown {
				reason = vbxd.ReasonShutdown
			}
			timeout := time.Duration(h.cfg.ShutdownTimeout) * time.Millisecond
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			err := h.rt.Shutdown(ctx, reason)
			cancel()
			if err != nil {
				h.log.Errorf("Beendigung: %v", err)
			}
			changes <- svc.Status{State: svc.Stopped}
			return false, 0
		case svc.Pause:
			if err := h.rt.Pause(); err != nil {
				h.log.Errorf("Pause: %v", err)
			}
			current = svc.Status{State: svc.Paused, Accepts: accepted}
			changes <- current
		case svc.Continue:
			if err := h.rt.Continue(); err != nil {
				h.log.Errorf("Continue: %v", err)
			}
			current = svc.Status{State: svc.Running, Accepts: accepted}
			changes <- current
		}
	}

	// Kanal geschlossen: Dienst kontrolliert beenden.
	timeout := time.Duration(h.cfg.ShutdownTimeout) * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	_ = h.rt.Shutdown(ctx, vbxd.ReasonShutdown)
	return false, 0
}
