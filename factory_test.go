package vbxd

import (
	"fmt"
	"os"
	"testing"

	"vbxd/api"
	"vbxd/logging"
)

// TestMain installiert für die Runtime-Tests dieselbe API-Implementierung, die
// auch VBXD beim Prozessstart installiert. Ohne diese Installation würde jede
// api.Start-Prozedur erwartungsgemäß mit ErrAPIUnavailable abbrechen.
var testAPIFactory APIFactory

func TestMain(m *testing.M) {
	testAPIFactory = func(cfg APIServerConfig, log *logging.Logger) APIServer {
		readAllowed := cfg.ReadAllowed
		return api.New(api.Config{
			Bind:            cfg.Bind,
			APIKey:          cfg.APIKey,
			AuthEnabled:     cfg.AuthEnabled,
			TLSCert:         cfg.TLSCert,
			TLSKey:          cfg.TLSKey,
			AllowedMethods:  cfg.AllowedMethods,
			MaxBodyBytes:    cfg.MaxBodyBytes,
			AccessCheck:     cfg.AccessCheck,
			ReadAllowed:     &readAllowed,
			ServiceName:     cfg.ServiceName,
			StartedAt:       cfg.StartedAt,
			HealthCheck:     cfg.HealthCheck,
			TimerCalendar:   cfg.TimerCalendar,
			CalendarEnabled: cfg.CalendarEnabled,
			APIActive:       cfg.APIActive,
		}, log, cfg.Handler)
	}
	SetAPIFactory(testAPIFactory)

	if err := setupTestPublisher(); err != nil {
		fmt.Fprintf(os.Stderr, "Testherausgeber: %v\n", err)
		os.Exit(1)
	}
	code := m.Run()
	os.RemoveAll(testPublisherDir)
	os.Exit(code)
}
