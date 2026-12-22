// Package servicecmd setzt die 'service'-Unterbefehle von VBXD um.
//
// Das Paket ist die Betriebssystem-Dienstverwaltung von vbxd.
package servicecmd

import (
	"fmt"
	"os"
	"strings"

	"vbxd"
	"vbxd/cli"
	"vbxd/logging"
	"vbxd/service"
)

// HelpText beschreibt die service-Unterbefehle für die Hilfeausgabe.
const HelpText = `  service install <konfiguration.json> [--exe <pfad>]
                          Dienst installieren (Windows: Dienst, Linux: systemd)
  service uninstall <name> [--purge]
                          Dienst deinstallieren
  service eventlog
                          Ereignisquelle VBX registrieren oder reparieren
                          (Administrator; unter Windows)`

// Run führt eine service-Aktion aus. args beginnt mit der Aktion.
func Run(args []string, usage func()) error {
	if len(args) == 0 {
		usage()
	}
	action := args[0]
	pos, f, err := cli.ParseFlags(args[1:])
	if err != nil {
		return err
	}

	switch action {
	case "install":
		if len(pos) != 1 {
			usage()
		}
		return Install(pos[0], f)
	case "uninstall":
		if len(pos) != 1 {
			usage()
		}
		if err := service.Uninstall(pos[0]); err != nil {
			return err
		}
		fmt.Printf("Dienst '%s' entfernt.\n", pos[0])
		if f.Purge {
			if err := os.Remove(vbxd.ConfigPath(pos[0])); err != nil && !os.IsNotExist(err) {
				return err
			}
			fmt.Printf("Konfiguration '%s' gelöscht.\n", vbxd.ConfigPath(pos[0]))
		}
		return nil
	case "eventlog":
		if len(pos) != 0 {
			usage()
		}
		if err := logging.EnsureEventSource(); err != nil {
			return err
		}
		fmt.Printf("Ereignisquelle '%s' registriert.\n", logging.EventSource)
		return nil
	case "start", "stop", "status", "pause", "continue", "failguard", "run":
		return fmt.Errorf("'service %s' ist entfallen; die laufende Dienststeuerung erfolgt über das Betriebssystem (Windows: sc.exe, Linux: systemctl)", action)
	default:
		return fmt.Errorf("unbekannte service-Aktion %q", action)
	}
}

// RunService startet den Dienst im internen Dienstmodus oder als
// Containerprozess. Der Aufruf erfolgt ausschließlich durch den
// Betriebssystem-Dienstmanager oder den Container-Entrypoint; service.Run
// lehnt einen manuellen Vordergrundstart ab.
func RunService(name, configPath string) error {
	return service.Run(name, configPath)
}

// Install bereitet die Konfiguration auf und installiert den Dienst.
func Install(configArg string, f cli.Flags) error {
	cfg, configPath, err := cli.PrepareInstall(configArg, f)
	if err != nil {
		return err
	}
	opts := service.InstallOptions{ExePath: f.Exe, StartType: cfg.Service.StartType, User: cfg.Service.Account}
	if err := service.Install(cfg, configPath, opts); err != nil {
		return err
	}
	fmt.Printf("Dienst '%s' installiert.\n  Programm:      %s\n  Konfiguration: %s\n  Starttyp:      %s\n",
		cfg.Name, cfg.Program, configPath, cfg.Service.StartType)
	if env, err := service.ServiceEnvironment(); err == nil && len(env) > 0 {
		fmt.Printf("  Umgebung:      %s\n", strings.Join(env, "; "))
	}
	fmt.Printf("Starten mit: %s\n", cli.StartHint(cfg.Name))
	return nil
}
