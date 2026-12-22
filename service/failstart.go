package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"vbxd"
	"vbxd/logging"
)

// failStartThreshold ist die plattformübergreifende Grenze für
// aufeinanderfolgende Fehlstarts. Sie entspricht der Windows-Grenze und darf
// nicht verändert werden.
const failStartThreshold = 5

// errFailStartLimitReached signalisiert, dass kein weiterer automatischer
// Startversuch zugelassen wird. Der Dienststart wird dann sauber beendet
// (Exit-Code 0), damit systemd oder Docker nicht erneut neu starten.
var errFailStartLimitReached = errors.New("Fehlstartgrenze erreicht")

// failStartState ist der persistente Zustand des Fehlstartzählers.
type failStartState struct {
	FailedStarts int    `json:"failed_starts"`
	LastError    string `json:"last_error,omitempty"`
	UpdatedAt    string `json:"updated_at,omitempty"`
}

// failStartStore kapselt die persistente Ablage des Fehlstartzählers. Die
// Tests ersetzen sie durch eine kontrollierte Implementierung.
type failStartStore interface {
	Read(name string) (failStartState, error)
	Write(name string, state failStartState) error
}

// failStartLogger ist die minimale Protokollschnittstelle des Zählers.
type failStartLogger interface {
	Infof(string, ...any)
	Warnf(string, ...any)
	Errorf(string, ...any)
	Criticalf(string, ...any)
}

// fileFailStartStore speichert den Zähler unterhalb des bestehenden
// VBXD-Datenverzeichnisses. Im Container liegt VBXD_HOME auf einem Named
// Volume; damit überlebt der Zähler Container-Neustarts und Neuerstellungen.
type fileFailStartStore struct {
	dir string
}

func defaultFailStartStore() failStartStore {
	return fileFailStartStore{dir: filepath.Join(vbxd.Home(), "state", "failstarts")}
}

func (s fileFailStartStore) path(name string) string {
	return filepath.Join(s.dir, failStateName(name)+".json")
}

func (s fileFailStartStore) Read(name string) (failStartState, error) {
	data, err := os.ReadFile(s.path(name))
	if err != nil {
		if os.IsNotExist(err) {
			return failStartState{}, nil
		}
		return failStartState{}, err
	}
	var state failStartState
	if err := json.Unmarshal(data, &state); err != nil {
		return failStartState{}, fmt.Errorf("Fehlstartzähler %s ist ungültig: %w", s.path(name), err)
	}
	if state.FailedStarts < 0 {
		state.FailedStarts = 0
	}
	if state.FailedStarts > failStartThreshold {
		state.FailedStarts = failStartThreshold
	}
	return state, nil
}

func (s fileFailStartStore) Write(name string, state failStartState) error {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	data = append(data, '\n')

	target := s.path(name)
	tmp, err := os.CreateTemp(s.dir, ".failstarts-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, target); err != nil {
		// Unter Windows kann ein vorhandenes Ziel den Rename verhindern.
		// Der Zähler ist nicht sicherheitskritisch; in diesem Fall wird das
		// Ziel entfernt und der Rename wiederholt.
		if removeErr := os.Remove(target); removeErr == nil {
			if retryErr := os.Rename(tmpName, target); retryErr == nil {
				return nil
			}
		}
		os.Remove(tmpName)
		return err
	}
	return nil
}

// failStateName erzeugt aus einem Dienstnamen oder Konfigurationspfad einen
// sicheren Dateinamen.
func failStateName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return "vbxd"
	}
	name = filepath.Base(name)
	var b strings.Builder
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z',
			r >= 'A' && r <= 'Z',
			r >= '0' && r <= '9',
			r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	out := strings.Trim(b.String(), "_")
	if out == "" {
		return "vbxd"
	}
	if len(out) > 120 {
		out = out[:120]
	}
	return out
}

// failStateKey liefert den stabilen Schlüssel für den Fehlstartzähler. Im
// systemd-Betrieb ist das der Dienstname; im Container wird der Name aus dem
// Konfigurationspfad abgeleitet, weil der Containerstart ohne Dienstnamen
// erfolgt.
func failStateKey(name, configPath string) string {
	if strings.TrimSpace(name) != "" {
		return name
	}
	base := filepath.Base(strings.TrimSpace(configPath))
	base = strings.TrimSuffix(base, filepath.Ext(base))
	if strings.TrimSpace(base) != "" {
		return base
	}
	return "vbxd"
}

// failStartGuard führt den persistenten Fehlstartzähler für Linux und den
// Containerbetrieb. Er zählt pro Startversuch genau einmal, setzt den Zähler
// nach einem erfolgreichen Start zurück und liefert nach dem fünften
// Fehlstart einen sauberen Prozessabschluss (Exit-Code 0), damit der
// Dienstmanager keinen weiteren automatischen Versuch unternimmt. Ein
// späterer ausdrücklicher Start (systemctl start bzw. docker start/restart)
// wird als manueller Startversuch zugelassen.
type failStartGuard struct {
	mu            sync.Mutex
	key           string
	display       string
	store         failStartStore
	log           failStartLogger
	count         int
	lastError     string
	readErr       error
	readErrLogged bool
	settled       bool
}

func newFailStartGuard(name, configPath string, store failStartStore, log failStartLogger) *failStartGuard {
	key := failStateKey(name, configPath)
	display := strings.TrimSpace(name)
	if display == "" {
		display = key
	}
	g := &failStartGuard{key: key, display: display, store: store}
	if store == nil {
		g.readErr = errors.New("kein Fehlstartzähler konfiguriert")
	} else if state, err := store.Read(key); err != nil {
		g.readErr = err
	} else {
		g.count = state.FailedStarts
		g.lastError = state.LastError
	}
	if log != nil {
		g.setLogger(log)
	}
	return g
}

func (g *failStartGuard) setLogger(log failStartLogger) {
	if g == nil || log == nil {
		return
	}
	g.mu.Lock()
	g.log = log
	var readErr error
	if g.readErr != nil && !g.readErrLogged {
		g.readErrLogged = true
		readErr = g.readErr
	}
	g.mu.Unlock()
	if readErr != nil {
		log.Warnf("Fehlstartzähler konnte nicht gelesen werden: %v; nach einem Fehlstart wird kein automatischer Neustart zugelassen", readErr)
	}
}

// Guard führt einen Startversuch aus und verbucht ihn genau einmal. Liefert
// der Start einen Fehler, wird er gezählt; bei einem erfolgreichen Start wird
// der Zähler zurückgesetzt. Nach dem fünften Fehlstart oder wenn der Zähler
// nicht zuverlässig gelesen/geschrieben werden kann, wird nil zurückgegeben
// (Exit-Code 0), damit kein automatischer Neustart erfolgt.
func (g *failStartGuard) Guard(start func() error) (retErr error) {
	if g == nil {
		return start()
	}
	g.mu.Lock()
	atLimit := g.count >= failStartThreshold
	lastError := g.lastError
	log := g.log
	g.mu.Unlock()
	if atLimit && log != nil {
		msg := fmt.Sprintf(
			"Dienst '%s': Die Fehlstartgrenze von %d aufeinanderfolgenden Fehlstarts ist erreicht; dieser ausdrückliche Start wird als manueller Startversuch ausgeführt.",
			g.display, failStartThreshold,
		)
		if strings.TrimSpace(lastError) != "" {
			msg += " Letzte Ursache: " + lastError
		}
		log.Warnf("%s", msg)
	}
	defer func() {
		if rec := recover(); rec != nil {
			err := fmt.Errorf("Panic: %v", rec)
			g.logPanic(err)
			retErr = g.failure(err)
			if errors.Is(retErr, errFailStartLimitReached) {
				retErr = nil
			}
		}
	}()
	if err := start(); err != nil {
		retErr = g.failure(err)
		if errors.Is(retErr, errFailStartLimitReached) {
			retErr = nil
		}
		return retErr
	}
	g.success()
	return nil
}

func (g *failStartGuard) logPanic(err error) {
	g.mu.Lock()
	log := g.log
	g.mu.Unlock()
	if log != nil {
		log.Criticalf("Dienst '%s': %v", g.display, err)
	}
}

// failure verbucht einen fehlgeschlagenen Startversuch. Nach einem bereits
// erfolgreichen Start wird kein weiterer Fehlstart gezählt (etwa bei einem
// Fehler beim späteren Herunterfahren). Der Zähler wird bei Erreichen der
// Grenze nicht weiter erhöht; ein manueller Fehlversuch aktualisiert nur die
// letzte Fehlerursache und beendet den Prozess wieder mit Exit-Code 0.
func (g *failStartGuard) failure(err error) error {
	if g == nil || err == nil {
		return err
	}
	g.mu.Lock()
	if g.settled {
		g.mu.Unlock()
		return err
	}
	g.settled = true
	if g.count < failStartThreshold {
		g.count++
	}
	count := g.count
	g.lastError = err.Error()
	readErr := g.readErr
	store, key, log := g.store, g.key, g.log
	g.mu.Unlock()

	if store == nil {
		if log != nil {
			log.Criticalf(
				"Dienst '%s': kein persistenter Fehlstartzähler verfügbar; nach dem Fehlstart %v wird kein automatischer Neustart zugelassen.",
				g.display, err,
			)
		}
		return errFailStartLimitReached
	}

	state := failStartState{
		FailedStarts: count,
		LastError:    err.Error(),
		UpdatedAt:    time.Now().UTC().Format(time.RFC3339),
	}
	writeErr := store.Write(key, state)
	if readErr != nil || writeErr != nil {
		if log != nil {
			if writeErr != nil {
				log.Errorf("Fehlstartzähler konnte nicht geschrieben werden: %v", writeErr)
			}
			if readErr != nil {
				log.Errorf("Fehlstartzähler konnte nicht gelesen werden: %v", readErr)
			}
			log.Criticalf(
				"Dienst '%s': Der Fehlstartzähler ist nicht zuverlässig; nach dem Fehlstart %v wird kein automatischer Neustart zugelassen. Nach Behebung der Ursache den Dienst manuell starten.",
				g.display, err,
			)
		}
		return errFailStartLimitReached
	}

	if count >= failStartThreshold {
		if log != nil {
			log.Criticalf(
				"Dienst '%s' hat nach %d aufeinanderfolgenden Fehlstarts die Fehlstartgrenze erreicht und wird nicht automatisch neu gestartet. Letzte Ursache: %v. Nach Behebung der Ursache kann der Dienst manuell gestartet werden.",
				g.display, count, err,
			)
		}
		return errFailStartLimitReached
	}
	if log != nil {
		log.Warnf("Dienststart fehlgeschlagen (%d von %d aufeinanderfolgenden Fehlstarts): %v", count, failStartThreshold, err)
	}
	return err
}

// success setzt den Zähler nach einem erfolgreichen Start zurück. Die letzte
// Fehlerursache bleibt im Zustand erhalten und ist zusätzlich im Log
// protokolliert.
func (g *failStartGuard) success() {
	if g == nil {
		return
	}
	g.mu.Lock()
	if g.settled {
		g.mu.Unlock()
		return
	}
	g.settled = true
	lastError := g.lastError
	g.count = 0
	store, key, log := g.store, g.key, g.log
	g.mu.Unlock()

	if store == nil {
		return
	}
	state := failStartState{
		FailedStarts: 0,
		LastError:    lastError,
		UpdatedAt:    time.Now().UTC().Format(time.RFC3339),
	}
	if err := store.Write(key, state); err != nil && log != nil {
		log.Warnf("Fehlstartzähler konnte nicht zurückgesetzt werden: %v", err)
	}
}

// failStartFallbackLogger stellt sicher, dass auch ein Fehler vor der
// regulären Loggerinitialisierung nachvollziehbar protokolliert wird. Der
// Logger wird erst bei Bedarf geöffnet, damit der normale Dienststart keine
// zusätzliche Logdatei anlegt.
func failStartFallbackLogger(key string) *logging.Logger {
	service := strings.TrimSpace(key)
	if service == "" {
		service = "vbxd"
	}
	log, err := logging.New(logging.Options{
		Level:   "info",
		File:    filepath.Join(vbxd.Home(), "logs", failStateName(service)+".log"),
		Service: service,
	})
	if err != nil {
		return nil
	}
	return log
}
