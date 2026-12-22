// Package apibridge verbindet die VBXD-Runtime mit der HTTP-Server-
// implementierung aus vbxd/api.
//
// Der Kern vbxd kennt nur die Schnittstelle vbxd.APIServer und die
// hostneutrale Konfiguration vbxd.APIServerConfig. VBXD installiert diese
// Brücke beim Prozessstart.
package apibridge

import (
	"vbxd"
	"vbxd/api"
	"vbxd/logging"
)

// New erzeugt einen HTTP-Server aus der hostneutralen Konfiguration.
func New(cfg vbxd.APIServerConfig, log *logging.Logger) vbxd.APIServer {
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

// Install macht die HTTP-Serverimplementierung für vbxd.NewRuntime verfügbar.
func Install() {
	vbxd.SetAPIFactory(New)
}
