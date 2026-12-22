// vbxd: Laufzeit für VBX-Programme im Dienstbetrieb.
//
// vbxd enthält sowohl die HTTP-API-Funktionalität als auch den
// Dienstbetrieb. Es gibt keine weiteren Produktvarianten. VBXD läuft als
// Betriebssystemdienst; unter Linux ist zusätzlich der Containerbetrieb möglich.
//
//	vbxd service install <konfiguration.json> [--exe <pfad>]
//	vbxd service uninstall <name> [--purge]
//	vbxd service eventlog (Administrator; unter Windows)
//	vbxd apikey approve|status <konfiguration.json>
//	vbxd token
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"vbxd"
	"vbxd/apibridge"
	"vbxd/cli"
	"vbxd/logging"
	"vbxd/servicecmd"
)

// Version wird beim Build per -ldflags "-X main.Version=..." gesetzt.
var Version = "dev"

func help() string {
	return fmt.Sprintf(`vbxd %s — VBX-Dienstruntime (Dienst und HTTP-API)

Aufruf:
%s

  apikey approve <konfiguration.json>
                          einmalige API-Schlüsselinitialisierung freigeben (Administrator)
  apikey status <konfiguration.json>
                          Initialisierungsstatus der API-Schlüsselablage anzeigen

  token                   neuen API-Token erzeugen und ausgeben
                          (unabhängig von Konfiguration und Dienstinstallation)

Die laufende Dienststeuerung erfolgt über das Betriebssystem:
  Windows:  sc.exe start|stop|pause|continue|query <name>
  Linux:    systemctl start|stop|status vbxd-<name>.service
            (Pause/Continue werden von systemd nicht unterstützt)

VBXD läuft als Betriebssystemdienst. Ein direkter Vordergrundstart ist nicht
vorgesehen.

  vbxd -h | --help | help   diese Hilfe
  vbxd -v | --version       Version

Containerbetrieb (Linux):
  VBXD_CONTAINER=1 aktiviert den Containerstart ohne Kommandozeilenargumente
  VBXD_CONFIG      Pfad zur Dienstkonfiguration (z. B. /etc/vbxd.json)
  VBXD_HOME        Datenverzeichnis (z. B. /var/lib/vbxd)

Umgebungsvariablen: VBX_FFMPEG, VBX_PLUGIN_PATH, VBX_PLUGIN_CACHE und
VBX_SIGN_DIR werden bei 'service install' aus der aktuellen Umgebung in den
Dienst übernommen (wie bei VBXR). VBXD sucht den öffentlichen Signaturschlüssel
in VBX_SIGN_DIR oder neben der VBXD-EXE.

Datenverzeichnis: %s (Umgebungsvariable VBXD_HOME hat Vorrang)`,
		Version, servicecmd.HelpText, vbxd.Home())
}

func usage() {
	fmt.Fprintln(os.Stderr, help())
	os.Exit(2)
}

func die(err error) {
	fmt.Fprintln(os.Stderr, "vbxd: "+err.Error())
	os.Exit(1)
}

func main() {
	logging.SetVersion(Version)
	// VBXD stellt sowohl Dienstintegration als auch HTTP-API bereit. Die
	// Installation der API-Brücke ist ein reiner Kompositionsschritt; der
	// Kern bleibt unverändert.
	apibridge.Install()

	args := os.Args[1:]
	if len(args) == 0 {
		if strings.TrimSpace(os.Getenv("VBXD_CONTAINER")) == "1" {
			// Auch eine fehlende VBXD_CONFIG wird im Dienststartpfad
			// (service.Run) als Fehlstart gezählt, damit daraus keine
			// unbegrenzte Container-Neustartschleife entsteht.
			configPath := strings.TrimSpace(os.Getenv("VBXD_CONFIG"))
			if err := servicecmd.RunService("", configPath); err != nil {
				die(err)
			}
			return
		}
		usage()
	}
	switch args[0] {
	case "-h", "--help", "help", "/?":
		fmt.Println(help())
		return
	case "-v", "--version", "version":
		fmt.Println("vbxd " + Version)
		return
	}

	var err error
	switch args[0] {
	case "run":
		err = fmt.Errorf("'vbxd run' ist entfallen; Dienstprogramme werden mit 'vbxd service install' installiert und über den Betriebssystem-Dienstmanager gestartet")
	case "--service":
		// Interner Dienstmodus des Betriebssystem-Dienstmanagers. Der Aufruf
		// wird von service.Run abgelehnt, wenn er nicht durch SCM oder
		// systemd erfolgt. Der Containerstart läuft ohne Argumente über
		// VBXD_CONTAINER=1.
		if len(args) != 3 {
			usage()
		}
		err = servicecmd.RunService(args[1], args[2])
	case "service":
		err = servicecmd.Run(args[1:], usage)
	case "apikey":
		err = cli.APIKeyDispatch(args[1:], usage)
	case "token":
		err = cli.TokenDispatch(args[1:], usage)
	default:
		if strings.EqualFold(filepath.Ext(args[0]), ".vbb") {
			err = fmt.Errorf("der direkte Programmstart ist entfallen; ein Dienstprogramm wird mit 'vbxd service install' installiert und über den Betriebssystem-Dienstmanager gestartet")
		} else {
			fmt.Fprintf(os.Stderr, "unbekannter Befehl: %s\n\n%s\n", args[0], help())
			os.Exit(2)
		}
	}
	if err != nil {
		die(err)
	}
}
