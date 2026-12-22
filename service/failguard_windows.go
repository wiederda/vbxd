//go:build windows

package service

import (
	"errors"
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	failGuardThreshold = 5
	failedStartsValue  = "FailedStarts"
)

// failGuardLogger ist die minimale Protokollschnittstelle des Schutzmechanismus.
type failGuardLogger interface {
	Infof(string, ...any)
	Warnf(string, ...any)
	Errorf(string, ...any)
	Criticalf(string, ...any)
	EventSecurityOperationFailed(error)
}

// failGuardStore kapselt den persistenten Fehlstartzähler.
type failGuardStore interface {
	ReadFailedStarts(name string) (int, error)
	WriteFailedStarts(name string, count int) error
}

// failGuardSCM kapselt die Windows-Dienstkonfiguration, die der
// Fehlstartschutz auswertet oder ändert.
type failGuardSCM interface {
	StartType(name string) (uint32, error)
	SetStartType(name string, startType uint32) error
	RecoveryActions(name string) ([]uint32, error)
	ClearRecoveryActions(name string) error
}

// failGuardOps ist die Schnittstelle des Fehlstartschutzes für den
// Dienststart. Tests können sie durch eine aufzeichnende Implementierung
// ersetzen.
type failGuardOps interface {
	markStartSuccess(name string, log failGuardLogger)
	markStartFailure(name string, log failGuardLogger)
}

// failGuard implementiert den Windows-Fehlstartschutz auf Basis des
// bestehenden Registry-Zählers und der Dienstkonfiguration.
type failGuard struct {
	store failGuardStore
	scm   failGuardSCM
}

func (g *failGuard) markStartSuccess(name string, log failGuardLogger) {
	if g == nil || g.store == nil {
		return
	}
	if err := g.store.WriteFailedStarts(name, 0); err != nil && log != nil {
		log.Warnf("Fehlstartzähler konnte nicht zurückgesetzt werden: %v", err)
	}
}

// markStartFailure zählt einen erfolglosen Start und greift nach fünf
// aufeinanderfolgenden Fehlstarts in die Windows-Dienstkonfiguration ein.
func (g *failGuard) markStartFailure(name string, log failGuardLogger) {
	if g == nil || g.store == nil || g.scm == nil {
		return
	}

	// Der Mechanismus gilt nur für den Starttyp Automatisch. Bei einem
	// manuellen oder deaktivierten Dienst wird der Zähler zurückgesetzt,
	// damit ein späteres Zurücksetzen auf Automatisch wieder mit fünf
	// Versuchen beginnt.
	if startType, typeErr := g.scm.StartType(name); typeErr == nil && startType != windows.SERVICE_AUTO_START {
		if err := g.store.WriteFailedStarts(name, 0); err != nil && log != nil {
			log.Warnf("Fehlstartzähler konnte nicht zurückgesetzt werden: %v", err)
		}
		if log != nil {
			log.Infof("Fehlstartschutz: Dienst '%s' ist nicht auf Automatisch gesetzt; Zähler zurückgesetzt.", name)
		}
		return
	}

	n, err := g.store.ReadFailedStarts(name)
	if err != nil {
		if log != nil {
			log.Warnf("Fehlstartzähler konnte nicht geöffnet werden: %v", err)
		}
		return
	}
	n++
	if err := g.store.WriteFailedStarts(name, n); err != nil {
		if log != nil {
			log.Warnf("Fehlstartzähler konnte nicht geschrieben werden: %v", err)
		}
		return
	}
	if n < failGuardThreshold {
		if log != nil {
			log.Warnf("Dienststart fehlgeschlagen (%d von %d aufeinanderfolgenden Fehlstarts).", n, failGuardThreshold)
		}
		return
	}

	startType, err := g.scm.StartType(name)
	if err != nil {
		if log != nil {
			log.Errorf("Starttyp des Dienstes konnte nicht geprüft werden: %v", err)
			log.EventSecurityOperationFailed(err)
		}
		return
	}
	if startType != windows.SERVICE_AUTO_START {
		if log != nil {
			log.Infof("Fehlstartschutz greift nicht: Dienst '%s' ist nicht auf Automatisch gesetzt.", name)
		}
		return
	}
	if err := g.scm.SetStartType(name, windows.SERVICE_DEMAND_START); err != nil {
		if log != nil {
			if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
				log.Criticalf(
					"Dienst '%s' konnte nach %d Fehlstarts nicht auf Manuell gesetzt werden: %v. Das erforderliche Recht SERVICE_CHANGE_CONFIG fehlt oder wurde verweigert; ein Administrator muss den Starttyp in der Windows-Dienstverwaltung ändern.",
					name, n, err,
				)
			} else {
				log.Criticalf(
					"Dienst '%s' konnte nach %d Fehlstarts nicht auf Manuell gesetzt werden: %v. Ein Administrator muss den Starttyp in der Windows-Dienstverwaltung ändern.",
					name, n, err,
				)
			}
			log.EventSecurityOperationFailed(err)
		}
		return
	}
	if log != nil {
		log.Criticalf(
			"Dienst '%s' wurde nach %d aufeinanderfolgenden Fehlstarts von Automatisch auf Manuell gesetzt und bleibt gestoppt. Ein Administrator muss den Starttyp ausdrücklich wieder auf Automatisch setzen.",
			name, n,
		)
	}

	// Bestehende SCM-Recovery-Aktionen würden den Dienst trotz manuellem
	// Starttyp erneut starten und damit den Fehlstartschutz umgehen. Sie
	// werden deshalb im Zuge der Umstellung entfernt.
	g.disableRecoveryActions(name, log)

	// Nach dem Eingriff beginnt ein späteres Zurücksetzen auf Automatisch
	// wieder mit einem frischen Zähler.
	if err := g.store.WriteFailedStarts(name, 0); err != nil && log != nil {
		log.Warnf("Fehlstartzähler konnte nicht zurückgesetzt werden: %v", err)
	}
}

func (g *failGuard) disableRecoveryActions(name string, log failGuardLogger) {
	actions, err := g.scm.RecoveryActions(name)
	if err != nil {
		if log != nil {
			log.Criticalf("SCM-Recovery-Aktionen des Dienstes '%s' konnten nicht geprüft werden: %v", name, err)
			log.EventSecurityOperationFailed(fmt.Errorf("SCM-Recovery-Aktionen prüfen: %w", err))
		}
		return
	}
	hasActions := false
	for _, action := range actions {
		if action != windows.SC_ACTION_NONE {
			hasActions = true
			break
		}
	}
	if !hasActions {
		return
	}
	if err := g.scm.ClearRecoveryActions(name); err != nil {
		if log != nil {
			log.Criticalf(
				"SCM-Recovery-Aktionen des Dienstes '%s' konnten nach der Umstellung auf Manuell nicht entfernt werden: %v. Ein Administrator muss die Wiederherstellungskonfiguration prüfen.",
				name, err,
			)
			log.EventSecurityOperationFailed(err)
		}
		return
	}
	if log != nil {
		log.Infof("SCM-Recovery-Aktionen des Dienstes '%s' wurden entfernt, damit der Fehlstartschutz nicht umgangen wird.", name)
	}
}

// registryFailGuardStore verwendet den bestehenden Registry-Schlüssel
// HKCU\Software\VBX\Services\<name>.
type registryFailGuardStore struct{}

func failGuardKey(name string) (registry.Key, error) {
	path := `Software\VBX\Services\` + name
	key, _, err := registry.CreateKey(registry.CURRENT_USER, path, registry.QUERY_VALUE|registry.SET_VALUE)
	return key, err
}

func (registryFailGuardStore) ReadFailedStarts(name string) (int, error) {
	key, err := failGuardKey(name)
	if err != nil {
		return 0, err
	}
	defer key.Close()
	n, _, err := key.GetIntegerValue(failedStartsValue)
	if err != nil {
		return 0, nil
	}
	return int(n), nil
}

func (registryFailGuardStore) WriteFailedStarts(name string, count int) error {
	key, err := failGuardKey(name)
	if err != nil {
		return err
	}
	defer key.Close()
	return key.SetDWordValue(failedStartsValue, uint32(count))
}

// windowsFailGuardSCM verwendet die Windows-Dienstkonfiguration über SCM.
type windowsFailGuardSCM struct{}

func (windowsFailGuardSCM) StartType(name string) (uint32, error) {
	return currentStartType(name)
}

func (windowsFailGuardSCM) SetStartType(name string, startType uint32) error {
	return setStartType(name, startType)
}

func (windowsFailGuardSCM) RecoveryActions(name string) ([]uint32, error) {
	return queryRecoveryActions(name)
}

func (windowsFailGuardSCM) ClearRecoveryActions(name string) error {
	return clearRecoveryActions(name)
}

func serviceHandle(name string, access uint32) (windows.Handle, error) {
	scm, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return 0, err
	}
	ptr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		windows.CloseServiceHandle(scm)
		return 0, err
	}
	h, err := windows.OpenService(scm, ptr, access)
	windows.CloseServiceHandle(scm)
	if err != nil {
		return 0, err
	}
	return h, nil
}

func currentStartType(name string) (uint32, error) {
	h, err := serviceHandle(name, windows.SERVICE_QUERY_CONFIG)
	if err != nil {
		return 0, err
	}
	defer windows.CloseServiceHandle(h)
	var needed uint32
	err = windows.QueryServiceConfig(h, nil, 0, &needed)
	if err != nil && !errors.Is(err, windows.ERROR_INSUFFICIENT_BUFFER) {
		return 0, err
	}
	if needed == 0 {
		return 0, errors.New("Dienstkonfiguration ist leer")
	}
	buf := make([]byte, needed)
	qsc := (*windows.QUERY_SERVICE_CONFIG)(unsafe.Pointer(&buf[0]))
	if err := windows.QueryServiceConfig(h, qsc, needed, &needed); err != nil {
		return 0, err
	}
	return qsc.StartType, nil
}

func setStartType(name string, startType uint32) error {
	h, err := serviceHandle(name, windows.SERVICE_CHANGE_CONFIG)
	if err != nil {
		return err
	}
	defer windows.CloseServiceHandle(h)
	return windows.ChangeServiceConfig(
		h,
		windows.SERVICE_NO_CHANGE,
		startType,
		windows.SERVICE_NO_CHANGE,
		nil, nil, nil, nil, nil, nil, nil,
	)
}

func queryRecoveryActions(name string) ([]uint32, error) {
	h, err := serviceHandle(name, windows.SERVICE_QUERY_CONFIG)
	if err != nil {
		return nil, err
	}
	defer windows.CloseServiceHandle(h)

	needed := uint32(1024)
	for {
		buf := make([]byte, needed)
		err := windows.QueryServiceConfig2(h, windows.SERVICE_CONFIG_FAILURE_ACTIONS, &buf[0], needed, &needed)
		if err == nil {
			if uint32(len(buf)) < uint32(unsafe.Sizeof(windows.SERVICE_FAILURE_ACTIONS{})) {
				return nil, errors.New("SCM-Recovery-Konfiguration ist unvollständig")
			}
			fa := (*windows.SERVICE_FAILURE_ACTIONS)(unsafe.Pointer(&buf[0]))
			if fa.ActionsCount == 0 || fa.Actions == nil {
				return nil, nil
			}
			raw := unsafe.Slice(fa.Actions, int(fa.ActionsCount))
			actions := make([]uint32, len(raw))
			for i, action := range raw {
				actions[i] = action.Type
			}
			return actions, nil
		}
		if !errors.Is(err, windows.ERROR_INSUFFICIENT_BUFFER) {
			return nil, err
		}
		if needed <= uint32(len(buf)) {
			return nil, err
		}
	}
}

func clearRecoveryActions(name string) error {
	h, err := serviceHandle(name, windows.SERVICE_CHANGE_CONFIG)
	if err != nil {
		return err
	}
	defer windows.CloseServiceHandle(h)
	// Entspricht mgr.Service.ResetRecoveryActions: ActionsCount bleibt 0,
	// der Zeiger zeigt auf einen gültigen SC_ACTION-Puffer.
	empty := make([]windows.SC_ACTION, 1)
	actions := windows.SERVICE_FAILURE_ACTIONS{Actions: &empty[0]}
	return windows.ChangeServiceConfig2(
		h,
		windows.SERVICE_CONFIG_FAILURE_ACTIONS,
		(*byte)(unsafe.Pointer(&actions)),
	)
}
