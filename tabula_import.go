package main

// Migration from db-dev (Tabula), which this app replaces (ADR-001 D4). The
// reading lives in internal/connimport; this file turns what was read into
// saved connections and states plainly what could not come along.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"tablepro-go/internal/connimport"
)

// TabulaMigrationRequest asks for the db-dev profile to be migrated.
type TabulaMigrationRequest struct {
	// Dir is the db-dev profile directory; empty means ~/.tabula (or
	// $TABULA_HOME).
	Dir string `json:"dir"`
	// Apply saves the result. Without it the call only reports.
	Apply bool `json:"apply"`
}

// TabulaMigration is the report of one migration step.
type TabulaMigration struct {
	Profile connimport.TabulaProfile `json:"profile"`
	// Rows are the connections that would be (or were) saved.
	Rows []ConnImportRow `json:"rows"`
	// Skipped are the connections that were not, with why.
	Skipped []ConnImportSkip `json:"skipped"`
	// Notes explain the whole profile: what was read, what was left behind.
	Notes []string `json:"notes"`
	// Imported counts saved connections and favorites.
	Connections int `json:"connections"`
	Favorites   int `json:"favorites"`
}

// TabulaMigrationStatus summarizes the db-dev profile found on this machine,
// so the UI can decide whether to show the migration notice at all.
func (a *App) TabulaMigrationStatus() connimport.TabulaProfile {
	dir, err := connimport.TabulaDir()
	if err != nil {
		return connimport.TabulaProfile{}
	}
	return connimport.InspectTabula(dir)
}

// MigrateFromTabula reads a db-dev profile and saves its connections and
// query favorites. Append-only, like the other importers: existing
// connections are never overwritten.
func (a *App) MigrateFromTabula(req TabulaMigrationRequest) (TabulaMigration, error) {
	dir := strings.TrimSpace(req.Dir)
	if dir == "" {
		var err error
		if dir, err = connimport.TabulaDir(); err != nil {
			return TabulaMigration{}, err
		}
	}
	out := TabulaMigration{Profile: connimport.InspectTabula(dir)}
	if !out.Profile.Exists {
		return out, fmt.Errorf("没有找到 db-dev 的配置目录：%s", dir)
	}
	rows, missing, err := connimport.ParseTabula(filepath.Join(dir, "connections.json"))
	if err != nil {
		return out, err
	}

	a.connectionsMu.Lock()
	defer a.connectionsMu.Unlock()
	existing := map[string]bool{}
	for _, c := range a.savedConnections {
		existing[strings.ToLower(strings.TrimSpace(c.Name))] = true
	}
	for _, row := range rows {
		if row.Engine == "" {
			out.Skipped = append(out.Skipped, ConnImportSkip{Where: row.Name, Reason: "没有引擎类型"})
			continue
		}
		if reason := unsupportedEngineReason(row.Engine); reason != "" {
			out.Skipped = append(out.Skipped, ConnImportSkip{Where: row.Name, Reason: reason})
			continue
		}
		if row.Engine != "sqlite" && strings.TrimSpace(row.Host) == "" {
			out.Skipped = append(out.Skipped, ConnImportSkip{Where: row.Name, Reason: "没有主机"})
			continue
		}
		unique := uniqueConnectionName(row.Name, existing)
		if unique != row.Name {
			out.Notes = append(out.Notes, fmt.Sprintf("连接 %s 已存在，导入为 %s", row.Name, unique))
		}
		id, err := newSecretID()
		if err != nil {
			return out, fmt.Errorf("生成连接 ID: %w", err)
		}
		cfg := tabulaConfig(id, unique, row)
		out.Rows = append(out.Rows, ConnImportRow{
			Name: unique, Engine: cfg.Type, Host: cfg.Host, Port: cfg.Port,
			Database: cfg.Database, User: cfg.Username, SSL: cfg.SSLMode, Source: "db-dev",
		})
		if req.Apply {
			a.savedConnections = append(a.savedConnections, cfg)
			out.Connections++
		}
	}
	if missing > 0 {
		out.Notes = append(out.Notes, fmt.Sprintf(
			"%d 个连接的口令只存在系统密钥库里，无法读出：首次连接时填写一次", missing))
	}
	if len(out.Profile.LeftBehind) > 0 {
		out.Notes = append(out.Notes, "未迁移的文件："+strings.Join(out.Profile.LeftBehind, "、"))
	}

	if req.Apply {
		if n := a.importTabulaFavorites(dir); n > 0 {
			out.Favorites = n
			_ = a.saveFavorites()
		}
		if out.Connections > 0 || out.Favorites > 0 {
			a.saveToFile()
		}
	}
	return out, nil
}

func uniqueConnectionName(name string, existing map[string]bool) string {
	name = strings.TrimSpace(name)
	unique := name
	for n := 2; existing[strings.ToLower(unique)]; n++ {
		unique = fmt.Sprintf("%s (%d)", name, n)
	}
	existing[strings.ToLower(unique)] = true
	return unique
}

// tabulaConfig turns one db-dev connection into this app's saved shape. The
// tunnel and certificate paths come along; db-dev's Env label has no field
// here, so it is written into the name in brackets when set.
func tabulaConfig(id, name string, row connimport.TabulaRow) ConnectionConfig {
	cfg := ConnectionConfig{
		ID:         id,
		Name:       name,
		Type:       row.Engine,
		Host:       row.Host,
		Port:       row.Port,
		Username:   row.User,
		Password:   row.Password,
		Database:   row.Database,
		SSLMode:    importerSSLMode(row.SSL),
		Color:      row.Color,
		Group:      strings.TrimSpace(row.Environment),
		RootCA:     row.TLS.RootCA,
		ClientCert: row.TLS.ClientCert,
		ClientKey:  row.TLS.ClientKey,
	}
	if row.SSH.Enabled {
		cfg.SSH = SSHConfig{
			Enabled: true, Host: row.SSH.Host, Port: row.SSH.Port, User: row.SSH.User,
			Password: row.SSH.Password, KeyFile: row.SSH.KeyFile, Passphrase: row.SSH.Passphrase,
		}
	}
	if cfg.Type == "sqlite" {
		// A SQLite "host" is the file path; this app stores it in Database only.
		cfg.Database, cfg.Host = row.Host, ""
	}
	if cfg.Port == 0 {
		cfg.Port = defaultPortForEngine(cfg.Type)
	}
	return cfg
}

// importTabulaFavorites copies db-dev's query favorites into this app's list,
// skipping ones already present (same title and statement).
func (a *App) importTabulaFavorites(dir string) int {
	path := filepath.Join(dir, "favorites.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	var list []struct {
		Title   string    `json:"title"`
		SQL     string    `json:"sql"`
		Folder  string    `json:"folder"`
		Driver  string    `json:"driver"`
		Created time.Time `json:"createdAt"`
	}
	if err := json.Unmarshal(data, &list); err != nil {
		return 0
	}
	a.favoritesMu.Lock()
	defer a.favoritesMu.Unlock()
	have := map[string]bool{}
	for _, f := range a.favorites {
		have[f.Name+"\x00"+f.SQL] = true
	}
	n := 0
	for _, f := range list {
		if f.Title == "" || f.SQL == "" || have[f.Title+"\x00"+f.SQL] {
			continue
		}
		id, err := newSecretID()
		if err != nil {
			break
		}
		a.favorites = append(a.favorites, FavoriteEntry{
			ID: id, Name: f.Title, SQL: f.SQL, Folder: strings.TrimSpace(f.Folder),
			ConnID: f.Driver, CreatedAt: f.Created.UnixMilli(),
		})
		have[f.Title+"\x00"+f.SQL] = true
		n++
	}
	return n
}
