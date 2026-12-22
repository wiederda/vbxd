package cli

import (
	"encoding/base64"
	"io"
	"os"
	"strings"
	"testing"
)

// TestGenerateAPITokenFormat prüft Präfix, Base64URL-Kodierung und die
// geforderte Entropie von 256 Bit.
func TestGenerateAPITokenFormat(t *testing.T) {
	token, err := GenerateAPIToken()
	if err != nil {
		t.Fatalf("unerwarteter Fehler: %v", err)
	}
	if !strings.HasPrefix(token, APITokenPrefix) {
		t.Fatalf("Präfix fehlt: %q", token)
	}
	raw := strings.TrimPrefix(token, APITokenPrefix)
	if strings.ContainsAny(raw, "=+/") {
		t.Fatalf("kein Base64URL ohne Padding: %q", raw)
	}
	buf, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		t.Fatalf("Token ist nicht dekodierbar: %v", err)
	}
	if len(buf) != 32 {
		t.Fatalf("Entropie: %d Byte, erwartet 32", len(buf))
	}
}

// TestGenerateAPITokenUnique stellt sicher, dass jeder Aufruf einen neuen
// Token liefert.
func TestGenerateAPITokenUnique(t *testing.T) {
	seen := make(map[string]bool, 100)
	for i := 0; i < 100; i++ {
		token, err := GenerateAPIToken()
		if err != nil {
			t.Fatalf("Aufruf %d: %v", i, err)
		}
		if seen[token] {
			t.Fatalf("Token wiederholt: %q", token)
		}
		seen[token] = true
	}
}

// TestTokenDispatchOutput prüft die vollständige Konsolenausgabe und dass der
// Befehl ohne Konfiguration oder Dienstinstallation auskommt.
func TestTokenDispatchOutput(t *testing.T) {
	orig := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	dispatchErr := TokenDispatch(nil, func() { t.Fatal("usage aufgerufen") })
	os.Stdout = orig
	w.Close()
	if dispatchErr != nil {
		t.Fatalf("unerwarteter Fehler: %v", dispatchErr)
	}
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimRight(string(out), "\n"), "\n")
	if len(lines) != 2 || lines[0] != "API Token:" {
		t.Fatalf("Ausgabe: %q", string(out))
	}
	if !strings.HasPrefix(lines[1], APITokenPrefix) {
		t.Fatalf("Token-Zeile: %q", lines[1])
	}
}
