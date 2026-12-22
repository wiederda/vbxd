// Package configsize parst Größenangaben für Konfigurationen und rechnet sie
// in Byte-Werte um.
//
// Unterstützt werden dezimale Einheiten (KB, MB, GB) und binäre Einheiten
// (KiB, MiB, GiB), jeweils ohne Unterscheidung der Groß-/Kleinschreibung und
// mit optionalen Leerzeichen zwischen Zahl und Einheit. Dezimalwerte wie
// "1.5MB" sind zulässig. Nach der Umrechnung werden ausschließlich positive
// Byte-Werte als int64 verwendet.
package configsize

import (
	"encoding/json"
	"fmt"
	"math/big"
	"strconv"
	"strings"
)

var units = map[string]int64{
	"KB":  1000,
	"MB":  1000 * 1000,
	"GB":  1000 * 1000 * 1000,
	"KIB": 1 << 10,
	"MIB": 1 << 20,
	"GIB": 1 << 30,
}

// Parse rechnet eine Zeichenkette der Form "<Zahl><Einheit>" in Bytes um.
// Die Einheit ist Pflicht; Zahlen ohne Einheit werden von Parse abgelehnt.
// Akzeptiert werden ganzzahlige und dezimale Werte mit optionalen Leerzeichen
// zwischen Zahl und Einheit.
func Parse(s string) (int64, error) {
	raw := s
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, invalid(raw)
	}

	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i == 0 {
		return 0, invalid(raw)
	}
	fracDigits := 0
	if i < len(s) && s[i] == '.' {
		i++
		start := i
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
		}
		fracDigits = i - start
		if fracDigits == 0 {
			return 0, invalid(raw)
		}
	}
	numPart := s[:i]
	unitPart := strings.TrimSpace(s[i:])
	if unitPart == "" {
		return 0, invalid(raw)
	}
	for j := 0; j < len(unitPart); j++ {
		c := unitPart[j]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
			return 0, invalid(raw)
		}
	}
	factor, ok := units[strings.ToUpper(unitPart)]
	if !ok {
		return 0, invalid(raw)
	}

	value, ok := new(big.Int).SetString(strings.Replace(numPart, ".", "", 1), 10)
	if !ok {
		return 0, invalid(raw)
	}
	value.Mul(value, big.NewInt(factor))
	if fracDigits > 0 {
		scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(fracDigits)), nil)
		remainder := new(big.Int)
		value.QuoRem(value, scale, remainder)
		if remainder.Sign() != 0 {
			return 0, invalid(raw)
		}
	}
	if value.Sign() <= 0 {
		return 0, invalid(raw)
	}
	if !value.IsInt64() {
		return 0, overflow(raw)
	}
	return value.Int64(), nil
}

// ParseJSON parst einen JSON-Wert für eine Größenangabe. Numerische Werte
// werden als Bytes interpretiert; Zeichenketten werden über Parse mit
// Einheit umgerechnet. Der JSON-Wert null wird wie ein fehlender Wert
// behandelt und liefert 0 ohne Fehler.
func ParseJSON(data []byte) (int64, error) {
	raw := strings.TrimSpace(string(data))
	if raw == "" {
		return 0, invalid(raw)
	}
	if raw == "null" {
		return 0, nil
	}
	if raw[0] == '"' {
		var s string
		if err := json.Unmarshal(data, &s); err != nil {
			return 0, invalid(raw)
		}
		return Parse(s)
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		if ne, ok := err.(*strconv.NumError); ok && ne.Err == strconv.ErrRange {
			return 0, overflow(raw)
		}
		return 0, invalid(raw)
	}
	if n <= 0 {
		return 0, invalid(strconv.FormatInt(n, 10))
	}
	return n, nil
}

func invalid(raw string) error {
	return fmt.Errorf("ungültige Größenangabe %q", raw)
}

func overflow(raw string) error {
	return fmt.Errorf("ungültige Größenangabe %q: Wert überschreitet den zulässigen Byte-Bereich", raw)
}
