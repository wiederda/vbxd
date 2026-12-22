package vbxd

import (
	"context"
	"errors"
	"fmt"
	"time"

	"vbxd/logging"
)

// RunConfig startet die Runtime für eine bereits geladene Konfiguration und
// wartet, bis ctx endet. Der Logger wird aus der Konfiguration erstellt.
func RunConfig(ctx context.Context, cfg *Config) error {
	log, err := cfg.NewLogger()
	if err != nil {
		return err
	}
	defer log.Close()
	return runConfig(ctx, cfg, log, nil)
}

// RunConfigWithLogger startet die Runtime mit einem bereits geöffneten Logger.
// Der Aufrufer bleibt für das Schließen verantwortlich. Der Dienststart nutzt
// diesen Weg, damit Fehler schon vor der Runtime protokolliert werden können.
func RunConfigWithLogger(ctx context.Context, cfg *Config, log *logging.Logger) error {
	return runConfig(ctx, cfg, log, nil)
}

// RunConfigWithLoggerAndStartHook verhält sich wie RunConfigWithLogger und
// ruft onStarted nach einem erfolgreichen Runtime.Start auf. Der Linux- und
// Container-Dienststart nutzt den Hook, um den Fehlstartzähler sofort nach dem
// erfolgreichen Start zurückzusetzen, nicht erst beim späteren Beenden.
func RunConfigWithLoggerAndStartHook(ctx context.Context, cfg *Config, log *logging.Logger, onStarted func()) error {
	return runConfig(ctx, cfg, log, onStarted)
}

// runConfig enthält den gemeinsamen Ablauf der Run-Funktionen.
func runConfig(ctx context.Context, cfg *Config, log *logging.Logger, onStarted func()) error {
	initialized, err := PrepareAPIKey(cfg, log)
	if err != nil {
		log.Criticalf("API-Schlüssel: %v", err)
		log.EventServiceStartFailed(err)
		return err
	}
	if initialized {
		log.Infof("API-Schlüsselinitialisierung abgeschlossen; Programm wird nicht ausgeführt.")
		if onStarted != nil {
			onStarted()
		}
		return nil
	}

	rt, err := NewRuntime(cfg, log)
	if err != nil {
		log.Errorf("Dienststart: %v", err)
		log.EventServiceStartFailed(err)
		return err
	}
	if err := rt.Start(ctx); err != nil {
		log.Criticalf("Start fehlgeschlagen: %v", err)
		log.EventServiceStartFailed(err)
		return err
	}
	if onStarted != nil {
		onStarted()
	}

	<-ctx.Done()

	timeout := time.Duration(cfg.ShutdownTimeout) * time.Millisecond
	shutdownCtx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if err := rt.Shutdown(shutdownCtx, ReasonStop); err != nil {
		log.Criticalf("Beendigung: %v", err)
		if errors.Is(err, ErrShutdownTimeout) {
			return fmt.Errorf("Dienst reagiert nicht innerhalb von %s und wird abgebrochen: %w", timeout, err)
		}
		return err
	}
	return nil
}

// LoadConfigByName lädt die Konfiguration eines installierten Dienstes.
func LoadConfigByName(name string) (*Config, string, error) {
	path := ConfigPath(name)
	cfg, err := LoadConfig(path)
	if err != nil {
		return nil, path, err
	}
	return cfg, path, nil
}
