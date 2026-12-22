package main

import (
	"testing"

	"vbx-core/stdlib"
)

// TestVBXDDoesNotProvideWebNamespace prüft, dass VBXD den ausschließlich zu
// VBXW gehörenden Namespace web nicht registriert.
func TestVBXDDoesNotProvideWebNamespace(t *testing.T) {
	for _, name := range []string{
		"web.Query", "web.Write", "web.Html", "web.SessionSet",
	} {
		if _, ok := stdlib.Lookup(name); ok {
			t.Errorf("VBXD registriert %s; der Namespace gehört zu VBXW", name)
		}
	}
}
