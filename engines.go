package main

// Protocol-compatible engines: one wire protocol, one dialect, several product
// names. OceanBase's MySQL mode speaks the MySQL wire protocol, GreatSQL and
// StarRocks / Doris (FE query port) speak MySQL too, while openGauss, Huawei
// GaussDB and KingbaseES speak PostgreSQL's. The SQL dialect and catalog
// statements are shared through dbcore/sqltext.Normalize, so the client only
// needs to agree on which built-in driver opens the socket and which engine
// spelling the driver kind answers.

import (
	"database/sql"
	"strings"

	"github.com/Ben-guanzhi/dbcore"
	"github.com/Ben-guanzhi/dbcore/dm"
	"github.com/Ben-guanzhi/dbcore/mssql"
	"github.com/Ben-guanzhi/dbcore/mysql"
	"github.com/Ben-guanzhi/dbcore/oracle"
	"github.com/Ben-guanzhi/dbcore/postgres"
	"github.com/Ben-guanzhi/dbcore/sqlite"
)

// builtinEngineSpec is one compiled-in engine: the kernel kind it opens with,
// the port it conventionally listens on, and the SQL capability wrapper around
// a pool. Rule 5 says engine differences stay behind a capability interface, so
// this is the only table that knows engine names — every seam that used to
// carry its own switch over them reads from here instead, and the switches
// cannot drift apart (they already had: three of the four were missing 达梦).
type builtinEngineSpec struct {
	kind   dbcore.DatabaseKind
	port   int
	newSQL func(*sql.DB) dbcore.SQLDriver
}

var builtinEngineSpecs = map[string]builtinEngineSpec{
	"sqlite":     {dbcore.KindSQLite, 0, func(db *sql.DB) dbcore.SQLDriver { return sqlite.NewFromDB(db) }},
	"postgresql": {dbcore.KindPostgres, 5432, func(db *sql.DB) dbcore.SQLDriver { return postgres.NewFromDB(db) }},
	"mysql":      {dbcore.KindMySQL, 3306, func(db *sql.DB) dbcore.SQLDriver { return mysql.NewFromDB(db) }},
	"sqlserver":  {dbcore.KindMSSQL, 1433, func(db *sql.DB) dbcore.SQLDriver { return mssql.NewFromDB(db) }},
	"oracle":     {dbcore.KindOracle, 1521, func(db *sql.DB) dbcore.SQLDriver { return oracle.NewFromDB(db) }},
	// W14: DM8 has its own wire protocol, so its own driver package. It is an
	// engine of its own here rather than an Oracle alias: the dictionary and
	// paging differ in the places this client uses (see dbcore/dm/catalog.go).
	"dm": {dbcore.KindDM, 5236, func(db *sql.DB) dbcore.SQLDriver { return dm.NewFromDB(db) }},
}

// builtinEngineSpecFor resolves a persisted engine spelling (with aliases) onto
// its built-in spec. ok is false when this build compiles no driver for it.
func builtinEngineSpecFor(engineType string) (builtinEngineSpec, bool) {
	spec, ok := builtinEngineSpecs[builtinEngine(engineType)]
	return spec, ok
}

// engineAliases maps a protocol-compatible engine spelling onto the built-in
// engine that serves it. The keys are exactly what ConnectionConfig.Type
// persists; the values are the built-in identifiers the rest of the code
// already branches on.
var engineAliases = map[string]string{
	"oceanbase":  "mysql", // MySQL 模式, 默认端口 2881
	"greatsql":   "mysql",
	"starrocks":  "mysql", // FE 查询端口 9030
	"doris":      "mysql", // FE 查询端口 9030
	"opengauss":  "postgresql",
	"gaussdb":    "postgresql",
	"kingbase":   "postgresql",
	"kingbasees": "postgresql",
	// 达梦 DM 的两种写法指向同一个内核引擎；不写这一条 dameng 就落不到
	// builtinEngineSpecs，会被当成另一种引擎报给内核。
	"dameng": "dm",
}

// builtinEngine canonicalizes an engine spelling onto its built-in driver's
// identifier: aliases resolve to "mysql" / "postgresql", everything else comes
// back as written. sqlite / sqlserver / oracle / redis have no alias.
func builtinEngine(engineType string) string {
	if base, ok := engineAliases[strings.ToLower(strings.TrimSpace(engineType))]; ok {
		return base
	}
	return engineType
}

// unsupportedEngines names the engines this build RECOGNIZES but cannot open, and
// why. It is empty today — DM used to be listed here, and became a real engine in
// W14 once an Apache-2.0 driver was found — but the mechanism stays: the honest
// answer for an engine nobody can open is a named reason, not "unknown engine".
var unsupportedEngines = map[string]string{}

// unsupportedEngineReason returns why an engine cannot be opened, or "".
func unsupportedEngineReason(engineType string) string {
	return unsupportedEngines[strings.ToLower(strings.TrimSpace(engineType))]
}

// engineDefaultPort fills the port a new connection starts from. Aliases keep
// their own conventional ports (OceanBase 2881, StarRocks/Doris 9030); the
// PG-compatible engines reuse 5432.
func engineDefaultPort(engineType string) int {
	switch strings.ToLower(strings.TrimSpace(engineType)) {
	case "oceanbase":
		return 2881
	case "starrocks", "doris":
		return 9030
	case "opengauss", "gaussdb", "kingbase", "kingbasees":
		return 5432
	}
	return 0
}

// isMySQLLike reports whether the engine speaks the MySQL wire protocol. Every
// place that used to write conn.Type == "mysql" asks this instead, so
// OceanBase's MySQL mode and the other aliases branch the same way.
func isMySQLLike(engineType string) bool {
	return builtinEngine(engineType) == "mysql"
}

// isPostgresLike reports whether the engine speaks the PostgreSQL wire
// protocol (including openGauss / GaussDB / KingbaseES).
func isPostgresLike(engineType string) bool {
	return builtinEngine(engineType) == "postgresql"
}

// isDriverCatalogEngine reports whether this engine's catalog comes from its own
// driver rather than a kernel statement.
//
// W14: DM is such an engine. Its dictionary is Oracle-shaped but not Oracle — it
// has no ALL_TAB_IDENTITY_COLS, and its paging/identity details differ — so the
// driver carries DM-specific reads that the live suite exercises. Routing the
// client through them keeps ONE implementation instead of a second, unverified
// copy in sqltext.
func isDriverCatalogEngine(engineType string) bool {
	return builtinEngine(engineType) == "dm"
}
