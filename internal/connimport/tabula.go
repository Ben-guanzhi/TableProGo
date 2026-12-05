package connimport

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Reader for db-dev's (Tabula's) profile directory, so a user moving from the
// archived client keeps their connections. The directory is ~/.tabula, or
// TABULA_HOME when that is set. Everything here is read-only: nothing in the
// old profile is changed, so the migration can be repeated or undone.

// tabulaConnection is the on-disk shape of connections.json. Field names are
// the Go names because db-dev wrote the file without json tags.
type tabulaConnection struct {
	Name     string `json:"Name"`
	Driver   string `json:"Driver"`
	Host     string `json:"Host"`
	Port     int    `json:"Port"`
	User     string `json:"User"`
	Password string `json:"Password"`
	Database string `json:"Database"`
	Schema   string `json:"Schema"`
	File     string `json:"File"`
	Color    string `json:"Color"`
	Env      string `json:"Env"`

	SSHHost          string `json:"SSHHost"`
	SSHUser          string `json:"SSHUser"`
	SSHPassword      string `json:"SSHPassword"`
	SSHKeyFile       string `json:"SSHKeyFile"`
	SSHKeyPassphrase string `json:"SSHKeyPassphrase"`
	SSHPort          int    `json:"SSHPort"`

	SSL           bool   `json:"SSL"`
	SSLMode       string `json:"SSLMode"`
	SSLRootCA     string `json:"SSLRootCA"`
	SSLClientCert string `json:"SSLClientCert"`
	SSLClientKey  string `json:"SSLClientKey"`
}

// TabulaSSH is the tunnel settings of one db-dev connection.
type TabulaSSH struct {
	Enabled    bool
	Host       string
	Port       int
	User       string
	Password   string
	KeyFile    string
	Passphrase string
}

// TabulaTLS is the certificate configuration of one db-dev connection.
type TabulaTLS struct {
	RootCA     string
	ClientCert string
	ClientKey  string
}

// TabulaRow is one db-dev connection, with the parts the generic Row leaves
// out: the credentials (from the file's plaintext or the secrets.json
// fallback), the tunnel and the certificate paths.
type TabulaRow struct {
	Row
	Password    string
	SSH         TabulaSSH
	TLS         TabulaTLS
	Color       string
	Environment string
}

// TabulaProfile summarizes a db-dev profile for the migration notice: what is
// there, what this app can read and what it leaves alone.
type TabulaProfile struct {
	Dir         string `json:"dir"`
	Exists      bool   `json:"exists"`
	Connections int    `json:"connections"`
	// CanRead lists each file this app reads, with the feature it feeds.
	CanRead []string `json:"canRead"`
	// LeftBehind lists the files this app does not read.
	LeftBehind []string `json:"leftBehind"`
}

// TabulaDir returns db-dev's profile directory: $TABULA_HOME, else ~/.tabula.
func TabulaDir() (string, error) {
	if d := strings.TrimSpace(os.Getenv("TABULA_HOME")); d != "" {
		return d, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("定位 ~/.tabula: %w", err)
	}
	return filepath.Join(home, ".tabula"), nil
}

// tabulaMigrated pairs each file this app reads with the feature it feeds.
var tabulaMigrated = []struct{ file, why string }{
	{"connections.json", "连接（含 SSH 隧道与 TLS 证书设置）"},
	{"secrets.json", "连接口令（未存入系统密钥库的回退文件）"},
	{"favorites.json", "查询收藏"},
}

// tabulaLeftBehind names the files this app does not read: there is no
// counterpart to put their data into.
var tabulaLeftBehind = []string{
	"settings.json", "enums.json", "query-log.json", "boards.json", "diagram-layout.json",
	"vimrc", "ai-history.json", "write-audit.jsonl", "llm.json", "engines.json", "passcode.json",
	"mcp-tokens.json", "license.json", "format-presets.json", "workspace-config.json", "plugins",
}

// InspectTabula summarizes a db-dev profile.
func InspectTabula(dir string) TabulaProfile {
	rep := TabulaProfile{Dir: dir}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return rep
	}
	rep.Exists = true
	present := map[string]bool{}
	for _, e := range entries {
		present[e.Name()] = true
	}
	for _, m := range tabulaMigrated {
		if present[m.file] {
			rep.CanRead = append(rep.CanRead, m.file+" — "+m.why)
		}
	}
	for _, f := range tabulaLeftBehind {
		if present[f] {
			rep.LeftBehind = append(rep.LeftBehind, f)
		}
	}
	if present["connections.json"] {
		rows, _, err := parseTabulaFile(filepath.Join(dir, "connections.json"))
		if err == nil {
			rep.Connections = len(rows)
		}
	}
	return rep
}

// ParseTabula reads a db-dev connections.json and returns its connections plus
// the number of rows that should have a password but whose password lives only
// in the system keyring (db-dev's service com.tabula.app), which this app
// cannot read. Those rows import with an empty password.
func ParseTabula(path string) (rows []TabulaRow, missingKeyring int, err error) {
	return parseTabulaFile(path)
}

// parseTabulaFile reads the file and its sibling secrets.json fallback.
func parseTabulaFile(path string) ([]TabulaRow, int, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, 0, fmt.Errorf("读取 connections.json: %w", err)
	}
	return parseTabula(data, readTabulaSecrets(filepath.Join(filepath.Dir(path), "secrets.json")))
}

// parseTabula is ParseTabula without file access. Passwords come from the
// legacy plaintext in the file or from secrets.json (db-dev's fallback when the
// system keyring was unavailable). Entries that live only in the system
// keyring (service com.tabula.app) cannot be read from here: those rows get an
// empty password and are counted, so the user knows they will be asked once.
func parseTabula(data []byte, secrets map[string]string) ([]TabulaRow, int, error) {
	var list []tabulaConnection
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, 0, fmt.Errorf("解析 connections.json: %w", err)
	}
	var (
		out      []TabulaRow
		noSecret int
	)
	for _, c := range list {
		if c.Name == "" {
			continue
		}
		password := c.Password
		if password == "" {
			password = secrets[c.Name]
		}
		// Plaintext left in the file is the pre-keyring format and wins over
		// the fallback file.
		sshPassword, sshPassphrase := secrets[c.Name+"/ssh-password"], secrets[c.Name+"/ssh-key-passphrase"]
		if c.SSHPassword != "" {
			sshPassword = c.SSHPassword
		}
		if c.SSHKeyPassphrase != "" {
			sshPassphrase = c.SSHKeyPassphrase
		}
		row := TabulaRow{
			Row: Row{
				Name:     c.Name,
				Engine:   tabulaEngine(c.Driver),
				Host:     c.Host,
				Port:     c.Port,
				Database: c.Database,
				User:     c.User,
				SSL:      tabulaSSL(c.SSL, c.SSLMode),
				Source:   "db-dev",
			},
			Password:    password,
			Color:       c.Color,
			Environment: c.Env,
		}
		if row.Engine == "sqlite" {
			// db-dev keeps the file path in File; the generic row carries it in Host.
			row.Host, row.Database = c.File, c.File
		}
		if c.SSHHost != "" {
			row.SSH = TabulaSSH{
				Enabled: true, Host: c.SSHHost, Port: c.SSHPort, User: c.SSHUser,
				Password: sshPassword, KeyFile: c.SSHKeyFile, Passphrase: sshPassphrase,
			}
		}
		row.TLS = TabulaTLS{RootCA: c.SSLRootCA, ClientCert: c.SSLClientCert, ClientKey: c.SSLClientKey}
		// A SQLite file needs no password, so it is never "missing" one.
		if password == "" && row.Engine != "sqlite" {
			noSecret++
		}
		out = append(out, row)
	}
	return out, noSecret, nil
}

// tabulaEngine maps a db-dev driver name onto this app's engine spelling. An
// unmapped name stays as-is and the caller skips the row with the reason.
func tabulaEngine(driver string) string {
	switch d := strings.ToLower(strings.TrimSpace(driver)); {
	case d == "mysql":
		return "mysql"
	case d == "postgres", d == "postgresql", d == "pg":
		return "postgresql"
	case d == "sqlite", d == "sqlite3":
		return "sqlite"
	case d == "sqlserver", d == "mssql":
		return "sqlserver"
	case d == "clickhouse":
		return "clickhouse"
	default:
		return d
	}
}

// tabulaSSL folds db-dev's SSL flag and mode onto this app's SSLMode. An empty
// mode with SSL on means require (db-dev's own default).
func tabulaSSL(on bool, mode string) string {
	m := strings.ToLower(strings.TrimSpace(mode))
	switch m {
	case "verify-ca", "verify-full":
		return m
	case "disable":
		return "false"
	}
	if on || m == "require" {
		return "require"
	}
	return "false"
}

// readTabulaSecrets reads db-dev's fallback file. A missing or damaged file is
// an empty map, not an error: the fallback is optional. Keys are the connection
// name, optionally followed by "/ssh-password" or "/ssh-key-passphrase".
func readTabulaSecrets(path string) map[string]string {
	m := map[string]string{}
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}
