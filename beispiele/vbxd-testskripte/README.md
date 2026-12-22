# VBXD-Testskripte

Kleiner VBXD-Dienst zum Ausprobieren der Dienst-Einstiegspunkte, eines
Intervall-Timers und selbst registrierter HTTP-Routen. Die API bindet nur an
`127.0.0.1`; die Beispielrouten sind ohne Token erreichbar.

## Bauen und starten

Dienstprogramme müssen für VBXD als Linux- oder Windows-`.vbb` gebaut und
signiert sein. Falls noch keine lokale Signieridentität existiert, einmalig
`go run ./cmd/vbxc keygen` im Repository `vbxc` ausführen.

Linux (Bauen im Repository `vbxc`, Starten im Repository `vbxd`):

```bash
VBX_SIGN_DIR="$HOME/.sign" go run ./cmd/vbxc build linux \
  <pfad-zu-vbxd>/beispiele/vbxd-testskripte/VBXD-Testdienst.vb \
  -o <pfad-zu-vbxd>/beispiele/vbxd-testskripte/VBXD-Testdienst.vbb

VBX_SIGN_DIR="$HOME/.sign" \
VBXD_CONTAINER=1 \
VBXD_CONFIG="$PWD/beispiele/vbxd-testskripte/vbxd.json" \
go run ./cmd/vbxd
```

Der Vordergrundstart über `VBXD_CONTAINER=1` eignet sich zum Ausprobieren.
Mit `Ctrl+C` wird der Dienst beendet. Für den regulären Betrieb wird dieselbe
Konfiguration über `vbxd service install` und den Betriebssystem-Dienstmanager
verwendet.

## Routen

Während der Dienst läuft:

```bash
curl http://127.0.0.1:49181/example/status
curl http://127.0.0.1:49181/example/item/42
curl -X POST --data 'Hallo VBXD' http://127.0.0.1:49181/example/echo
```

`GET /` öffnet den integrierten VBXD-API-Explorer. `GET /health` ist die
automatische Health-Route. Die Testdienst-Routen zeigen JSON-Antworten,
Pfadparameter und den Request-Body.

## Dateien

- `VBXD-Testdienst.vb`: VBX-Quelltext mit `OnStart`, `OnStop`, Timer und API.
- `vbxd.json`: lokale Dienst- und API-Konfiguration.
- `VBXD-Testdienst.vbb` und `.sig`: beim Bauen erzeugte, ignorierte Artefakte.
