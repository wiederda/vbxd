package servicecmd

import "testing"

func TestUnknownAction(t *testing.T) {
	err := Run([]string{"unbekannt"}, func() { t.Fatal("usage darf nicht aufgerufen werden") })
	if err == nil {
		t.Fatal("unbekannte Aktion wurde akzeptiert")
	}
}

func TestRemovedControlActions(t *testing.T) {
	for _, action := range []string{"start", "stop", "status", "pause", "continue", "failguard", "run"} {
		if err := Run([]string{action}, func() {}); err == nil {
			t.Errorf("%s: Fehler erwartet", action)
		}
	}
}
