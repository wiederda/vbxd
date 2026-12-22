package configsize

import (
	"strings"
	"testing"
)

func TestParseUnitsAndFormats(t *testing.T) {
	valid := map[string]int64{
		"1000KB":      1000000,
		"10MB":        10000000,
		"100MB":       100000000,
		"1GB":         1000000000,
		"1KiB":        1024,
		"10MiB":       10485760,
		"1GiB":        1073741824,
		"10mb":        10000000,
		"10mib":       10485760,
		"1gib":        1073741824,
		"1000kb":      1000000,
		"10 MB":       10000000,
		"  10  MiB  ": 10485760,
		"10\tKB":      10000,
		"1.5MB":       1500000,
		"1.5MiB":      1572864,
		"0.5KB":       500,
		"0.000001MB":  1,
	}
	for in, want := range valid {
		got, err := Parse(in)
		if err != nil {
			t.Errorf("Parse(%q): unerwarteter Fehler: %v", in, err)
			continue
		}
		if got != want {
			t.Errorf("Parse(%q) = %d, erwartet %d", in, got, want)
		}
	}
}

func TestParseInvalidValues(t *testing.T) {
	invalid := []string{
		"",
		"10XB",
		"abc",
		"0MB",
		"-10MB",
		"10",
		"10B",
		"1.5.2MB",
		"1.MB",
		".5MB",
		"1e3MB",
		"10 MB extra",
		"+10MB",
		"0.0MB",
		"0.0001KB",
		"NaN",
	}
	for _, in := range invalid {
		if got, err := Parse(in); err == nil {
			t.Errorf("Parse(%q) = %d, Fehler erwartet", in, got)
		} else if !strings.Contains(err.Error(), "ungültige Größenangabe") || !strings.Contains(err.Error(), in) {
			t.Errorf("Parse(%q): unerwartete Fehlermeldung: %v", in, err)
		}
	}
}

func TestParseOverflow(t *testing.T) {
	for _, in := range []string{
		"999999999999999999999GiB",
		"9000000000000000000GB",
	} {
		if got, err := Parse(in); err == nil {
			t.Errorf("Parse(%q) = %d, Überlauffehler erwartet", in, got)
		} else if !strings.Contains(err.Error(), "überschreitet") {
			t.Errorf("Parse(%q): unerwartete Fehlermeldung: %v", in, err)
		}
	}
}

func TestParseJSON(t *testing.T) {
	valid := map[string]int64{
		`10485760`:   10485760,
		`"10MiB"`:    10485760,
		`"10mb"`:     10000000,
		`" 1.5 MB "`: 1500000,
		`null`:       0,
	}
	for in, want := range valid {
		got, err := ParseJSON([]byte(in))
		if err != nil {
			t.Errorf("ParseJSON(%s): unerwarteter Fehler: %v", in, err)
			continue
		}
		if got != want {
			t.Errorf("ParseJSON(%s) = %d, erwartet %d", in, got, want)
		}
	}

	invalid := []string{
		`0`,
		`-1`,
		`"0MB"`,
		`"-10MB"`,
		`"10"`,
		`"10XB"`,
		`true`,
		`{}`,
		`[]`,
		`999999999999999999999`,
	}
	for _, in := range invalid {
		if got, err := ParseJSON([]byte(in)); err == nil {
			t.Errorf("ParseJSON(%s) = %d, Fehler erwartet", in, got)
		}
	}
}
