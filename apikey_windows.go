//go:build windows

package vbxd

import (
	"crypto/subtle"
	"errors"
	"fmt"
	"os"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"

	"vbxd/logging"
)

const (
	apiKeyStatusValue    = "Status"
	apiKeyApprovedValue  = "Approved"
	apiKeySIDValue       = "AccountSID"
	apiKeySecretValue    = "Key"
	apiKeyStatusPending  = "Pending"
	apiKeyStatusComplete = "Completed"
)

var (
	modcrypt32             = windows.NewLazySystemDLL("crypt32.dll")
	modkernel32            = windows.NewLazySystemDLL("kernel32.dll")
	procCryptProtectData   = modcrypt32.NewProc("CryptProtectData")
	procCryptUnprotectData = modcrypt32.NewProc("CryptUnprotectData")
	procLocalFree          = modkernel32.NewProc("LocalFree")
)

type dataBlob struct {
	cbData uint32
	pbData *byte
}

// CRYPTPROTECT_UI_FORBIDDEN: keine UI-Prompts; DPAPI CurrentUser.
const cryptprotectUIForbidden = 0x1

func dpapiProtect(data []byte) ([]byte, error) {
	if len(data) == 0 {
		data = []byte{0}
	}
	in := dataBlob{cbData: uint32(len(data)), pbData: &data[0]}
	var out dataBlob
	r, _, err := procCryptProtectData.Call(
		uintptr(unsafe.Pointer(&in)),
		0, 0, 0, 0,
		cryptprotectUIForbidden,
		uintptr(unsafe.Pointer(&out)),
	)
	if r == 0 {
		return nil, err
	}
	defer procLocalFree.Call(uintptr(unsafe.Pointer(out.pbData)))
	result := make([]byte, out.cbData)
	copy(result, unsafe.Slice(out.pbData, out.cbData))
	return result, nil
}

func dpapiUnprotect(data []byte) ([]byte, error) {
	if len(data) == 0 {
		return nil, errors.New("leere Daten")
	}
	in := dataBlob{cbData: uint32(len(data)), pbData: &data[0]}
	var out dataBlob
	r, _, err := procCryptUnprotectData.Call(
		uintptr(unsafe.Pointer(&in)),
		0, 0, 0, 0,
		cryptprotectUIForbidden,
		uintptr(unsafe.Pointer(&out)),
	)
	if r == 0 {
		return nil, err
	}
	defer procLocalFree.Call(uintptr(unsafe.Pointer(out.pbData)))
	result := make([]byte, out.cbData)
	copy(result, unsafe.Slice(out.pbData, out.cbData))
	return result, nil
}

// registryRef beschreibt einen Registry-Pfad aus der Konfiguration.
type registryRef struct {
	root     registry.Key
	rootName string
	path     string
}

func parseRegistryPath(p string) (registryRef, error) {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return registryRef{}, errors.New("Registry-Pfad fehlt")
	}
	parts := strings.SplitN(trimmed, `\`, 2)
	rootName := strings.ToUpper(parts[0])
	path := ""
	if len(parts) == 2 {
		path = strings.Trim(parts[1], `\`)
	}
	var root registry.Key
	switch rootName {
	case "HKCU", "HKEY_CURRENT_USER":
		root = registry.CURRENT_USER
	case "HKLM", "HKEY_LOCAL_MACHINE":
		root = registry.LOCAL_MACHINE
	case "HKU", "HKEY_USERS":
		root = registry.USERS
	default:
		return registryRef{}, fmt.Errorf("nicht unterstützter Registry-Stamm %q (erwartet: HKCU oder HKLM)", parts[0])
	}
	if path == "" {
		return registryRef{}, fmt.Errorf("Registry-Pfad %q enthält keinen Schlüssel", p)
	}
	return registryRef{root: root, rootName: rootName, path: path}, nil
}

func openAPIKeyRegistry(cfg *Config, write bool) (registry.Key, error) {
	ref, err := parseRegistryPath(cfg.API.Authentication.Key)
	if err != nil {
		return 0, err
	}
	access := uint32(registry.QUERY_VALUE)
	if write {
		access |= registry.SET_VALUE
		k, _, err := registry.CreateKey(ref.root, ref.path, access)
		if err != nil {
			return 0, fmt.Errorf("Registry-Schlüssel %s\\%s: %w", ref.rootName, ref.path, err)
		}
		return k, nil
	}
	k, err := registry.OpenKey(ref.root, ref.path, access)
	if err != nil {
		return 0, fmt.Errorf("Registry-Schlüssel %s\\%s: %w", ref.rootName, ref.path, err)
	}
	return k, nil
}

// prepareProtectedAPIKey prüft Identität, Initialisierungsstatus und
// entschlüsselt beziehungsweise initialisiert den DPAPI-geschützten Schlüssel.
func prepareProtectedAPIKey(cfg *Config, log *logging.Logger) (bool, error) {
	sid, account, err := currentProcessIdentity()
	if err != nil {
		return false, fmt.Errorf("Prozessidentität: %w", err)
	}
	if isExcludedServiceAccount(sid) {
		return false, fmt.Errorf(
			"API-Schlüssel mit sec=true ist unter dem Windows-Standardkonto %s nicht zulässig; bitte ein lokales oder Domänen-Benutzerkonto als Dienstkonto verwenden",
			account,
		)
	}
	if err := verifyServiceAccount(cfg, sid, account); err != nil {
		return false, err
	}

	key, err := openAPIKeyRegistry(cfg, true)
	if err != nil {
		return false, err
	}
	defer key.Close()

	status, _, err := key.GetStringValue(apiKeyStatusValue)
	if err != nil && !errors.Is(err, registry.ErrNotExist) {
		return false, fmt.Errorf("Initialisierungsstatus lesen: %w", err)
	}
	approved, _, _ := key.GetIntegerValue(apiKeyApprovedValue)

	switch strings.ToLower(strings.TrimSpace(status)) {
	case strings.ToLower(apiKeyStatusComplete):
		storedSID, _, err := key.GetStringValue(apiKeySIDValue)
		if err != nil {
			return false, fmt.Errorf("gespeicherte Dienst-SID lesen: %w", err)
		}
		if strings.TrimSpace(storedSID) == "" {
			return false, errors.New("gespeicherte Dienst-SID fehlt; API-Schlüssel muss neu initialisiert werden")
		}
		if !strings.EqualFold(storedSID, sid.String()) {
			return false, fmt.Errorf(
				"API-Schlüssel wurde unter einer anderen Dienstidentität initialisiert (gespeichert: %s, aktuell: %s); bitte unter dem neuen Dienstkonto neu initialisieren",
				storedSID, sid.String(),
			)
		}
		raw, _, err := key.GetBinaryValue(apiKeySecretValue)
		if err != nil {
			return false, fmt.Errorf("verschlüsselter API-Schlüssel lesen: %w", err)
		}
		plain, err := dpapiUnprotect(raw)
		if err != nil {
			return false, fmt.Errorf("API-Schlüssel konnte nicht mit DPAPI CurrentUser entschlüsselt werden: %w", err)
		}
		defer wipe(plain)
		value := strings.TrimSpace(string(plain))
		if value == "" {
			return false, errors.New("entschlüsselter API-Schlüssel ist leer")
		}
		cfg.resolvedAPIKey = value
		return false, nil

	case "", strings.ToLower(apiKeyStatusPending):
		// Kein normaler Dienststart darf die Verschlüsselung selbst
		// auslösen. Ohne ausdrückliche Freigabe bleibt der Status Pending.
		if approved != 1 {
			return false, errors.New(
				"API-Schlüsselinitialisierung ist nicht freigegeben; ein Administrator muss sie mit 'vbxd apikey approve <konfiguration.json>' ausdrücklich freigeben",
			)
		}
		handover := cfg.HandoverPath()
		if strings.TrimSpace(handover) == "" {
			return false, errors.New("Übergabedatei für die API-Schlüsselinitialisierung fehlt (api.authentication.handover_file)")
		}
		// Die Freigabe ist einmalig: Sie wird vor dem Versuch verbraucht,
		// damit ein gewöhnlicher Neustart die Initialisierung nicht erneut
		// automatisch auslöst. Bei einem Fehler muss ein Administrator neu
		// freigeben.
		if err := key.SetDWordValue(apiKeyApprovedValue, 0); err != nil {
			return false, fmt.Errorf("Initialisierungsfreigabe verbrauchen: %w", err)
		}
		data, err := os.ReadFile(handover)
		if err != nil {
			return false, fmt.Errorf("Übergabedatei %s: %w", handover, err)
		}
		plain := []byte(strings.TrimSpace(string(data)))
		defer wipe(plain)
		if len(plain) == 0 {
			return false, fmt.Errorf("Übergabedatei %s enthält keinen API-Schlüssel", handover)
		}
		protected, err := dpapiProtect(plain)
		if err != nil {
			return false, fmt.Errorf("DPAPI-Verschlüsselung: %w", err)
		}
		defer wipe(protected)

		// Erst Pending/SID/Schlüssel schreiben, dann testweise
		// entschlüsseln. Completed wird erst nach erfolgreicher Prüfung
		// gesetzt.
		if err := key.SetStringValue(apiKeyStatusValue, apiKeyStatusPending); err != nil {
			return false, fmt.Errorf("Initialisierungsstatus schreiben: %w", err)
		}
		if err := key.SetStringValue(apiKeySIDValue, sid.String()); err != nil {
			return false, fmt.Errorf("Dienst-SID schreiben: %w", err)
		}
		if err := key.SetBinaryValue(apiKeySecretValue, protected); err != nil {
			return false, fmt.Errorf("verschlüsselten API-Schlüssel schreiben: %w", err)
		}
		checkRaw, _, err := key.GetBinaryValue(apiKeySecretValue)
		if err != nil {
			return false, fmt.Errorf("verschlüsselten API-Schlüssel prüfen: %w", err)
		}
		check, err := dpapiUnprotect(checkRaw)
		if err != nil {
			return false, fmt.Errorf("Testentschlüsselung: %w", err)
		}
		defer wipe(check)
		if subtle.ConstantTimeCompare(check, plain) != 1 {
			return false, errors.New("Testentschlüsselung lieferte einen abweichenden API-Schlüssel")
		}
		if err := key.SetStringValue(apiKeyStatusValue, apiKeyStatusComplete); err != nil {
			return false, fmt.Errorf("Initialisierungsstatus abschließen: %w", err)
		}
		if err := os.Remove(handover); err != nil && !os.IsNotExist(err) {
			if log != nil {
				log.Warnf("Übergabedatei %s konnte nach erfolgreicher Initialisierung nicht gelöscht werden: %v", handover, err)
			}
		}
		if log != nil {
			log.Infof("API-Schlüssel für Dienst '%s' wurde unter der Identität %s initialisiert.", cfg.Name, account)
		}
		return true, nil

	default:
		return false, fmt.Errorf("unbekannter API-Schlüssel-Initialisierungsstatus %q", status)
	}
}

// currentProcessIdentity liefert die SID und den Kontonamen des laufenden
// Prozesses.
func currentProcessIdentity() (*windows.SID, string, error) {
	token := windows.GetCurrentProcessToken()
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return nil, "", err
	}
	sid := user.User.Sid
	account, _, _, err := sid.LookupAccount("")
	if err != nil || strings.TrimSpace(account) == "" {
		account = sid.String()
	}
	return sid, account, nil
}

// isExcludedServiceAccount prüft die in Abschnitt 14.2 ausgeschlossenen
// Windows-Standardkonten.
func isExcludedServiceAccount(sid *windows.SID) bool {
	return sid.IsWellKnown(windows.WinLocalSystemSid) ||
		sid.IsWellKnown(windows.WinLocalServiceSid) ||
		sid.IsWellKnown(windows.WinNetworkServiceSid)
}

// verifyServiceAccount vergleicht die Prozess-SID mit dem tatsächlich für den
// Windows-Dienst konfigurierten Konto. Außerhalb eines Windows-Dienstes (etwa
// in Tests) ist die aktuelle Prozessidentität maßgeblich.
func verifyServiceAccount(cfg *Config, sid *windows.SID, account string) error {
	isService, err := svc.IsWindowsService()
	if err != nil {
		return fmt.Errorf("Dienstkontext prüfen: %w", err)
	}
	if !isService {
		return nil
	}
	configuredName, err := configuredServiceAccount(cfg.Name)
	if err != nil {
		return fmt.Errorf("Dienstkonto des Windows-Dienstes '%s' konnte nicht geprüft werden: %w", cfg.Name, err)
	}
	configuredSID, err := lookupAccountSID(configuredName)
	if err != nil {
		return fmt.Errorf("Dienstkonto %q: %w", configuredName, err)
	}
	if !sid.Equals(configuredSID) {
		return fmt.Errorf(
			"Prozessidentität %s stimmt nicht mit dem für den Dienst konfigurierten Konto %s (%s) überein",
			account, configuredName, configuredSID.String(),
		)
	}
	return nil
}

func configuredServiceAccount(name string) (string, error) {
	scm, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return "", err
	}
	defer windows.CloseServiceHandle(scm)
	ptr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return "", err
	}
	h, err := windows.OpenService(scm, ptr, windows.SERVICE_QUERY_CONFIG)
	if err != nil {
		return "", err
	}
	defer windows.CloseServiceHandle(h)
	var needed uint32
	err = windows.QueryServiceConfig(h, nil, 0, &needed)
	if err != nil && !errors.Is(err, windows.ERROR_INSUFFICIENT_BUFFER) {
		return "", err
	}
	if needed == 0 {
		return "", errors.New("Dienstkonfiguration ist leer")
	}
	buf := make([]byte, needed)
	qsc := (*windows.QUERY_SERVICE_CONFIG)(unsafe.Pointer(&buf[0]))
	if err := windows.QueryServiceConfig(h, qsc, needed, &needed); err != nil {
		return "", err
	}
	account := ""
	if qsc.ServiceStartName != nil {
		account = windows.UTF16PtrToString(qsc.ServiceStartName)
	}
	if strings.TrimSpace(account) == "" {
		account = "LocalSystem"
	}
	return account, nil
}

func lookupAccountSID(name string) (*windows.SID, error) {
	trimmed := strings.TrimSpace(name)
	switch strings.ToLower(trimmed) {
	case "", "localsystem", "system", `nt authority\system`:
		return windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	case "localservice", `nt authority\localservice`:
		return windows.CreateWellKnownSid(windows.WinLocalServiceSid)
	case "networkservice", `nt authority\networkservice`:
		return windows.CreateWellKnownSid(windows.WinNetworkServiceSid)
	}
	accountPtr, err := windows.UTF16PtrFromString(trimmed)
	if err != nil {
		return nil, err
	}
	sidBuf := make([]byte, 1024)
	sidLen := uint32(len(sidBuf))
	domainBuf := make([]uint16, 256)
	domainLen := uint32(len(domainBuf))
	var use uint32
	if err := windows.LookupAccountName(nil, accountPtr, (*windows.SID)(unsafe.Pointer(&sidBuf[0])), &sidLen, &domainBuf[0], &domainLen, &use); err != nil {
		return nil, err
	}
	return (*windows.SID)(unsafe.Pointer(&sidBuf[0])), nil
}

// ApproveAPIKey gibt die einmalige Initialisierung ausdrücklich frei. Die
// Funktion muss mit Administratorrechten ausgeführt werden und schreibt die
// Freigabe in den Registry-Zweig des tatsächlichen Dienstkontos.
func ApproveAPIKey(cfg *Config) (string, error) {
	if cfg == nil {
		return "", errors.New("keine Konfiguration")
	}
	if !cfg.API.Enabled || !cfg.API.Authentication.Enabled || !cfg.API.Authentication.Sec {
		return "", errors.New("die Konfiguration verwendet keine DPAPI-geschützte API-Schlüsselablage (api.enabled/authentication.enabled/sec)")
	}
	elevated, err := currentProcessElevated()
	if err != nil {
		return "", fmt.Errorf("Administratorrechte prüfen: %w", err)
	}
	if !elevated {
		return "", errors.New("die Freigabe muss mit Administratorrechten ausgeführt werden")
	}
	account, err := approvalTargetAccount(cfg)
	if err != nil {
		return "", err
	}
	sid, err := lookupAccountSID(account)
	if err != nil {
		return "", fmt.Errorf("Dienstkonto %q: %w", account, err)
	}
	if isExcludedServiceAccount(sid) {
		return "", fmt.Errorf("das Windows-Standardkonto %s ist für sec=true nicht zulässig; bitte zuerst ein lokales oder Domänen-Benutzerkonto als Dienstkonto konfigurieren", account)
	}
	ref, err := parseRegistryPath(cfg.API.Authentication.Key)
	if err != nil {
		return "", err
	}
	root := ref.root
	path := ref.path
	switch ref.root {
	case registry.CURRENT_USER:
		root = registry.USERS
		path = sid.String() + `\` + ref.path
	case registry.LOCAL_MACHINE:
		// HKLM ist maschinenweit und bereits durch die Administratorprüfung
		// geschützt.
	case registry.USERS:
		path = sid.String() + `\` + ref.path
	}
	key, _, err := registry.CreateKey(root, path, registry.SET_VALUE|registry.QUERY_VALUE)
	if err != nil {
		return "", fmt.Errorf("Registry-Schlüssel für die Freigabe öffnen: %w", err)
	}
	defer key.Close()
	if err := key.SetDWordValue(apiKeyApprovedValue, 1); err != nil {
		return "", fmt.Errorf("Initialisierungsfreigabe schreiben: %w", err)
	}
	if status, _, err := key.GetStringValue(apiKeyStatusValue); err != nil || strings.TrimSpace(status) == "" {
		if err := key.SetStringValue(apiKeyStatusValue, apiKeyStatusPending); err != nil {
			return "", fmt.Errorf("Initialisierungsstatus schreiben: %w", err)
		}
	}
	return fmt.Sprintf("Die API-Schlüsselinitialisierung für '%s' wurde für das Dienstkonto %s freigegeben.", cfg.Name, account), nil
}

func approvalTargetAccount(cfg *Config) (string, error) {
	if name, err := configuredServiceAccount(cfg.Name); err == nil && strings.TrimSpace(name) != "" {
		return name, nil
	}
	account := strings.TrimSpace(cfg.Service.Account)
	if account == "" {
		account = "LocalSystem"
	}
	return account, nil
}

func currentProcessElevated() (bool, error) {
	token := windows.GetCurrentProcessToken()
	defer token.Close()
	return token.IsElevated(), nil
}

// APIKeyInitializationStatus liefert den Status ohne den Schlüssel selbst.
func APIKeyInitializationStatus(cfg *Config) (string, error) {
	if cfg == nil {
		return "", errors.New("keine Konfiguration")
	}
	a := cfg.API.Authentication
	if !cfg.API.Enabled || !a.Enabled {
		return "API-Authentifizierung ist nicht aktiviert.", nil
	}
	if !a.Sec {
		if _, err := os.Stat(a.Key); err != nil {
			return "", fmt.Errorf("API-Schlüsseldatei %s: %w", a.Key, err)
		}
		return fmt.Sprintf("sec=false: Schlüsseldatei %s ist vorhanden (keine DPAPI-Initialisierung).", a.Key), nil
	}
	key, err := openAPIKeyRegistry(cfg, false)
	if err != nil {
		return "", err
	}
	defer key.Close()
	status, _, err := key.GetStringValue(apiKeyStatusValue)
	if errors.Is(err, registry.ErrNotExist) {
		return "nicht initialisiert", nil
	}
	if err != nil {
		return "", err
	}
	approved, _, _ := key.GetIntegerValue(apiKeyApprovedValue)
	sid, _, _ := key.GetStringValue(apiKeySIDValue)
	out := fmt.Sprintf("Status=%s Freigegeben=%v", status, approved == 1)
	if strings.TrimSpace(sid) != "" {
		out += " SID=" + sid
	}
	return out, nil
}

func wipe(b []byte) {
	for i := range b {
		b[i] = 0
	}
}
