package cli

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"io"
)

// APITokenPrefix kennzeichnet einen mit 'vbxd token' erzeugten Schlüssel.
const APITokenPrefix = "vbx_api_"

// apiTokenBytes ist die Anzahl der Zufallsbytes eines Tokens. 32 Byte
// entsprechen 256 Bit Entropie.
const apiTokenBytes = 32

// GenerateAPIToken erzeugt einen kryptografisch sicheren API-Token.
//
// Die Zufallsdaten stammen ausschließlich aus crypto/rand. Der Token wird als
// Base64URL ohne Padding ausgegeben; das Präfix dient der eindeutigen
// Kennzeichnung. Liefert die Zufallsquelle nicht die vollständige Menge an
// Bytes, wird ein Fehler zurückgegeben und kein Teil-Token erzeugt.
func GenerateAPIToken() (string, error) {
	buf := make([]byte, apiTokenBytes)
	if _, err := io.ReadFull(rand.Reader, buf); err != nil {
		return "", fmt.Errorf("kryptografische Zufallsquelle nicht verfügbar: %w", err)
	}
	return APITokenPrefix + base64.RawURLEncoding.EncodeToString(buf), nil
}

// TokenDispatch führt 'token' aus. Der Befehl erzeugt ausschließlich einen
// neuen Token und gibt ihn auf der Konsole aus. Er lädt keine Konfiguration,
// prüft keine Aktivierung und verändert weder Dateien noch Registry-Einträge.
func TokenDispatch(args []string, usage func()) error {
	pos, _, err := ParseFlags(args)
	if err != nil {
		return err
	}
	if len(pos) != 0 {
		usage()
	}
	token, err := GenerateAPIToken()
	if err != nil {
		return err
	}
	fmt.Println("API Token:")
	fmt.Println(token)
	return nil
}
