//go:build linux

package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"vbxd"
	"vbxd/logging"
)

const systemdDir = "/etc/systemd/system"

func unitName(name string) string { return "vbxd-" + name + ".service" }

func unitPath(name string) string { return filepath.Join(systemdDir, unitName(name)) }

// Install schreibt eine systemd-Unit und aktiviert sie je nach Starttyp.
func Install(cfg *vbxd.Config, configPath string, opts InstallOptions) error {
	if os.Geteuid() != 0 {
		return errors.New("Installation als root erforderlich (z. B. sudo vbxd service install ...)")
	}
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
	if _, err := os.Stat(unitPath(cfg.Name)); err == nil {
		return fmt.Errorf("Dienst '%s' existiert bereits (%s)", cfg.Name, unitPath(cfg.Name))
	}

	content := systemdUnitContent(cfg, configPath, exe, env, startType, opts.User)
	if err := os.WriteFile(unitPath(cfg.Name), []byte(content), 0o644); err != nil {
		return fmt.Errorf("Unit-Datei schreiben: %w", err)
	}
	if out, err := exec.Command("systemctl", "daemon-reload").CombinedOutput(); err != nil {
		return fmt.Errorf("systemctl daemon-reload: %v: %s", err, strings.TrimSpace(string(out)))
	}
	if startType != "disabled" {
		if out, err := exec.Command("systemctl", "enable", unitName(cfg.Name)).CombinedOutput(); err != nil {
			return fmt.Errorf("systemctl enable: %v: %s", err, strings.TrimSpace(string(out)))
		}
	}
	return nil
}

// Uninstall stoppt, deaktiviert und entfernt die Unit.
func Uninstall(name string) error {
	if os.Geteuid() != 0 {
		return errors.New("Deinstallation als root erforderlich (z. B. sudo vbxd service uninstall ...)")
	}
	_, _ = exec.Command("systemctl", "stop", unitName(name)).CombinedOutput()
	_, _ = exec.Command("systemctl", "disable", unitName(name)).CombinedOutput()
	if err := os.Remove(unitPath(name)); err != nil && !os.IsNotExist(err) {
		return err
	}
	_, _ = exec.Command("systemctl", "daemon-reload").CombinedOutput()
	_, _ = exec.Command("systemctl", "reset-failed", unitName(name)).CombinedOutput()
	return nil
}

// Start startet den Dienst.
func Start(name string) error { return systemctl("start", name) }

// Stop stoppt den Dienst.
func Stop(name string) error { return systemctl("stop", name) }

// Pause wird von systemd nicht unterstützt.
func Pause(string) error {
	return errors.New("Pause wird unter systemd nicht unterstützt")
}

// Continue wird von systemd nicht unterstützt.
func Continue(string) error {
	return errors.New("Continue wird unter systemd nicht unterstützt")
}

// Status liefert den systemd-Zustand als Text.
func Status(name string) (string, error) {
	out, _ := exec.Command("systemctl", "is-active", unitName(name)).Output()
	switch strings.TrimSpace(string(out)) {
	case "active":
		return "Running", nil
	case "activating":
		return "StartPending", nil
	case "deactivating":
		return "StopPending", nil
	case "failed":
		return "Failed", nil
	default:
		return "Stopped", nil
	}
}

// Run wird von systemd oder als Containerprozess gestartet.
func Run(name, configPath string) error {
	container := strings.TrimSpace(os.Getenv("VBXD_CONTAINER")) == "1"
	if !container && strings.TrimSpace(os.Getenv("INVOCATION_ID")) == "" {
		return errors.New("VBXD kann nur als systemd-Dienst oder Containerprozess gestartet werden; Dienstprogramme werden mit 'vbxd service install' installiert und über systemd gestartet")
	}

	// Der Fehlstartzähler wird vor dem Laden der Konfiguration gelesen. So
	// werden auch Fehler in Konfiguration, Signaturprüfung und Logger
	// gezählt. Der Ersatzlogger wird nur geöffnet, wenn die reguläre
	// Loggerinitialisierung keinen Logger liefert.
	key := failStateKey(name, configPath)
	guard := newFailStartGuard(name, configPath, defaultFailStartStore(), nil)
	var activeLog *logging.Logger
	var fallbackLog *logging.Logger
	fallbackTried := false
	defer func() {
		if activeLog != nil {
			_ = activeLog.Close()
		}
		if fallbackLog != nil {
			_ = fallbackLog.Close()
		}
	}()
	ensureLogger := func() {
		if activeLog != nil || fallbackLog != nil || fallbackTried {
			return
		}
		fallbackTried = true
		fallbackLog = failStartFallbackLogger(key)
		if fallbackLog != nil {
			guard.setLogger(fallbackLog)
		}
	}
	err := guard.Guard(func() (retErr error) {
		defer func() {
			if rec := recover(); rec != nil {
				ensureLogger()
				panic(rec)
			}
		}()
		if container && strings.TrimSpace(configPath) == "" {
			ensureLogger()
			return errors.New("Containerbetrieb: VBXD_CONFIG ist nicht gesetzt")
		}
		path, err := resolveConfigPath(name, configPath)
		if err != nil {
			ensureLogger()
			return err
		}
		// Reguläre Logausgaben gehen ausschließlich in die Logdatei; eine
		// Konsolenausgabe gibt es nicht.
		cfg, startupLog, err := vbxd.Startup(path)
		if startupLog != nil {
			activeLog = startupLog
			guard.setLogger(startupLog)
		} else {
			ensureLogger()
		}
		if err != nil {
			return err
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return vbxd.RunConfigWithLoggerAndStartHook(ctx, cfg, activeLog, guard.success)
	})
	return err
}

func systemctl(action, name string) error {
	out, err := exec.Command("systemctl", action, unitName(name)).CombinedOutput()
	if err != nil {
		return fmt.Errorf("systemctl %s %s: %v: %s", action, unitName(name), err, strings.TrimSpace(string(out)))
	}
	return nil
}
