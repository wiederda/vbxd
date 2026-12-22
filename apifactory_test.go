package vbxd

import (
	"errors"
	"testing"
)

// TestAPIUnavailableWithoutFactory stellt sicher, dass eine Runtime ohne
// installierte HTTP-API-Implementierung den API-Start und die
// Routenregistrierung mit einem nachvollziehbaren Fehler ablehnt. Ein stiller
// No-op wäre ein Sicherheitsrisiko, weil die VBB dann ohne laufenden Server
// weiterarbeitet.
func TestAPIUnavailableWithoutFactory(t *testing.T) {
	SetAPIFactory(nil)
	defer restoreTestAPIFactory()

	cfg := testConfig()
	cfg.API.Enabled = true
	rt := &Runtime{cfg: &cfg}

	if err := rt.APIStart(); !errors.Is(err, ErrAPIUnavailable) {
		t.Fatalf("APIStart = %v, erwartet %v", err, ErrAPIUnavailable)
	}
	if err := rt.APIRoute("GET", "/x", "Handler", false); !errors.Is(err, ErrAPIUnavailable) {
		t.Fatalf("APIRoute = %v, erwartet %v", err, ErrAPIUnavailable)
	}
	if err := rt.APIStop(); err != nil {
		t.Fatalf("APIStop ohne Server = %v", err)
	}
}

func TestAPIAvailable(t *testing.T) {
	restoreTestAPIFactory()
	if !APIAvailable() {
		t.Fatal("API-Implementierung ist nach der Testinstallation nicht verfügbar")
	}
}

// restoreTestAPIFactory stellt die von TestMain installierte Implementierung
// wieder her.
func restoreTestAPIFactory() {
	SetAPIFactory(testAPIFactory)
}
