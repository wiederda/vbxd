package vbxd

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestArchitectureBoundaries prüft die im Arbeitsauftrag festgelegten
// Abhängigkeitsgrenzen anhand der tatsächlich aufgelösten Importe. Der Test
// baut die Pakete nicht, sondern fragt go list; dadurch bleibt er schnell und
// erkennt auch indirekte Abhängigkeiten.
func TestArchitectureBoundaries(t *testing.T) {
	if testing.Short() {
		t.Skip("Architekturprüfung benötigt go list")
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go nicht gefunden")
	}
	root, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}

	deps := func(pkg string) map[string]bool {
		t.Helper()
		cmd := exec.Command("go", "list", "-deps", "-f", "{{.ImportPath}}", pkg)
		cmd.Dir = root
		out, err := cmd.Output()
		if err != nil {
			if ee, ok := err.(*exec.ExitError); ok {
				t.Fatalf("go list %s: %v\n%s", pkg, err, ee.Stderr)
			}
			t.Fatalf("go list %s: %v", pkg, err)
		}
		set := make(map[string]bool)
		for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			set[strings.TrimSpace(line)] = true
		}
		return set
	}

	core := deps("vbxd")
	if core["vbxd/api"] {
		t.Error("Kern vbxd importiert vbxd/api")
	}
	if core["vbxd/service"] {
		t.Error("Kern vbxd importiert vbxd/service")
	}
	if core["vbxd/apibridge"] {
		t.Error("Kern vbxd importiert vbxd/apibridge")
	}

	full := deps("./cmd/vbxd")
	if !full["vbxd/api"] || !full["vbxd/service"] {
		t.Error("VBXD muss API und Dienstintegration enthalten")
	}
}

// TestNoProductVariants stellt sicher, dass die abgeschafften Varianten
// vbxd-service und vbxd-api nicht wieder eingeführt werden. VBXD enthält
// Dienstbetrieb und HTTP-API in einem Einstiegspunkt.
func TestNoProductVariants(t *testing.T) {
	for _, dir := range []string{"./cmd/vbxd-service", "./cmd/vbxd-api"} {
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Errorf("%s existiert weiterhin", dir)
		}
	}
}
