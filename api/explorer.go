package api

import (
	_ "embed"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
)

// Die Ressourcen des API Explorers sind in VBXD eingebettet und benötigen
// weder CDN noch VBXW.
//
//go:embed explorer.html
var explorerHTML string

//go:embed explorer.css
var explorerCSS string

//go:embed explorer.js
var explorerJS string

// explorerRoute ist die für die Oberfläche bestimmte Sicht eines
// Registereintrags. Interne Handlerkennzeichner und Implementierungen werden
// nicht veröffentlicht.
type explorerRoute struct {
	Method      string `json:"method"`
	Path        string `json:"path"`
	Handler     string `json:"handler"`
	Source      string `json:"source"`
	RequireAuth bool   `json:"requireAuth"`
}

// explorerRoutes erzeugt die Routenliste für den API Explorer ausschließlich
// aus dem zentralen Routenregister. Die Explorer-Route selbst ist nicht Teil
// der Endpunktübersicht; sie bleibt ausschließlich dem Explorer vorbehalten.
func (s *Server) explorerRoutes() []explorerRoute {
	routes := s.Routes()
	out := make([]explorerRoute, 0, len(routes))
	for _, rt := range routes {
		if rt.Source == SourceVBXD && rt.kind == routeExplorer {
			continue
		}
		if rt.Source == SourceVBXD && rt.kind == routeTimer && !s.cfg.CalendarEnabled {
			continue
		}
		handler := rt.Handler
		if rt.Source == SourceVBXD {
			switch rt.kind {
			case routeHealth:
				handler = "Standard-Healthcheck"
			}
		}
		out = append(out, explorerRoute{
			Method:      rt.Method,
			Path:        rt.Path,
			Handler:     handler,
			Source:      string(rt.Source),
			RequireAuth: rt.RequireAuth,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Path == out[j].Path {
			return out[i].Method < out[j].Method
		}
		return out[i].Path < out[j].Path
	})
	return out
}

// serveExplorer liefert die automatisch aus dem Routenregister erzeugte
// HTML-Oberfläche. Die Route wurde bereits durch die normalen API-Prüfungen
// (OnAccess, Methode, Authentifizierung, Leseberechtigung) geführt.
func (s *Server) serveExplorer(w http.ResponseWriter, r *http.Request) {
	data, err := json.Marshal(s.explorerRoutes())
	if err != nil {
		http.Error(w, "API Explorer konnte nicht erstellt werden", http.StatusInternalServerError)
		return
	}
	page := strings.Replace(explorerHTML, "__EXPLORER_ROUTES__", string(data), 1)
	page = strings.Replace(page, "/*__EXPLORER_CSS__*/", explorerCSS, 1)
	page = strings.Replace(page, "/*__EXPLORER_JS__*/", explorerJS, 1)

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; connect-src 'self'; img-src data:; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write([]byte(page))
	}
}
