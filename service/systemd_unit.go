package service

import (
	"fmt"
	"path/filepath"
	"strings"

	"vbxd"
)

// systemdUnitContent erzeugt den Inhalt der systemd-Unit. Die Funktion ist
// bewusst plattformunabhängig, damit die erzeugte Unit auch auf anderen
// Systemen geprüft werden kann.
func systemdUnitContent(cfg *vbxd.Config, configPath, exe string, env []string, startType, user string) string {
	workDir := cfg.WorkingDir
	if workDir == "" {
		workDir = filepath.Dir(cfg.Program)
	}
	var b strings.Builder
	b.WriteString("[Unit]\n")
	b.WriteString("Description=" + firstNonEmpty(cfg.Description, cfg.DisplayName, cfg.Name) + "\n")
	b.WriteString("After=network.target\n")
	// VBXD führt den Fehlstartzähler selbst und beendet den Prozess nach dem
	// fünften Fehlstart sauber. Eine zusätzliche systemd-Startbegrenzung würde
	// denselben Fehler ein zweites Mal zählen und die Grenze verschieben.
	b.WriteString("# Der Fehlstartzähler wird von VBXD geführt; keine zweite Startbegrenzung.\n")
	b.WriteString("StartLimitIntervalSec=0\n\n")
	b.WriteString("[Service]\n")
	b.WriteString("Type=simple\n")
	b.WriteString(fmt.Sprintf("ExecStart=\"%s\" --service \"%s\" \"%s\"\n", exe, cfg.Name, configPath))
	b.WriteString("WorkingDirectory=" + workDir + "\n")
	b.WriteString("Environment=" + systemdEnvironmentValue("VBXD_HOME="+vbxd.Home()) + "\n")
	// Wie bei VBXR wirkende Umgebungsvariablen übernimmt die Unit aus der
	// Installationsumgebung. systemd selbst reicht die Shell-Umgebung nicht
	// weiter; deshalb werden die Werte fest in die Unit geschrieben.
	for _, kv := range env {
		b.WriteString("Environment=" + systemdEnvironmentValue(kv) + "\n")
	}
	b.WriteString("Restart=on-failure\nRestartSec=5\n")
	user = strings.TrimSpace(user)
	if strings.EqualFold(user, "LocalSystem") {
		user = ""
	}
	if user != "" {
		b.WriteString("User=" + user + "\n")
	}
	if startType != "disabled" {
		b.WriteString("\n[Install]\nWantedBy=multi-user.target\n")
	}
	return b.String()
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return "VBXD"
}
