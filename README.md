# vbxd

VBXD ist die Dienstruntime der VBX-Plattform. Sie führt für den Dienstbetrieb
kompilierte `.vbb`-Programme unter Windows (Service Control Manager), Linux
(systemd) und im Container aus und stellt die HTTP-API bereit.

## Modul

Modulpfad: `vbxd`

Der gemeinsame Kern liegt im Modul `vbx-core` und wird lokal über `go.mod`
eingebunden:

```go
require vbx-core v0.0.0

replace vbx-core => ../vbx-core
```

## Struktur

- `cmd/vbxd` – Einstiegspunkt (Dienstverwaltung, API-Schlüssel, Token)
- `*.go` – Runtime, Konfiguration, Lebenszyklus, Timer, Signaturprüfung
- `api` - HTTP-API, Explorer und Timer-Kalender
- `apibridge` - Verbindung zwischen Runtime und API
- `timercalendar` - Berechnung der geplanten Timer-Ausführungstage für den Kalender
- `service`, `servicecmd` – Dienstintegration und CLI
- `logging`, `configsize`, `cli`
- `docs/VBXD.md` – technische Dokumentation
- `deploy/vbxd/`, `beispiele/` – Beispiele und Testskripte
- `Dockerfile.vbxd`, `compose.vbxd.yaml` – Containerbetrieb

## Bauen und Testen

```bash
go build ./cmd/vbxd
go vet ./...
go test ./...
```

Bekannter vorbestehender Testfehler: `vbxd/api/TestExplorerEndpointUsesRegistryAndSecurity`
(Explorer-HTML enthält „FastAPI“ nicht).
