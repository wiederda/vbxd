package main

import (
	"strings"
	"testing"
)

// Die Hilfe muss alle Befehle nennen. Hinweise auf abgeschaffte Varianten
// dürfen nicht mehr erscheinen.
func TestHelpMentionsCommands(t *testing.T) {
	h := help()
	for _, want := range []string{
		"service install",
		"service uninstall",
		"service eventlog",
		"apikey approve",
		"apikey status",
		"token",
		"VBXD_CONTAINER",
		"VBXD_CONFIG",
	} {
		if !strings.Contains(h, want) {
			t.Errorf("Hilfe enthält %q nicht", want)
		}
	}
	for _, unwanted := range []string{"service run", "vbxd-service", "vbxd-api"} {
		if strings.Contains(h, unwanted) {
			t.Errorf("Hilfe nennt %q, obwohl es nicht mehr unterstützt wird", unwanted)
		}
	}
}
