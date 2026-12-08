package main

// Driver registration, in one place. The kernel's engine packages register a
// dbcore.Factory in their init(), which is what dbcore.Open dispatches on
// (方案 2 阶段 C). The third-party drivers (go-sql-driver, lib/pq, mattn) are
// gone: the kernel registers pgx + modernc + go-mssqldb + dameng instead, so
// this binary no longer carries a cgo SQLite build constraint.
//
// 波 100 对齐（dbstudio 先例）：Oracle 的纯 Go 驱动 (go-ora) costs ~13MB, so it
// is opt-in — build with `-tags oracle`; the default build serves MySQL /
// PostgreSQL / SQLite. SQL Server 与达梦 (dameng) registered here too, since
// their kernel packages are already a build dependency.

import (
	_ "github.com/Ben-guanzhi/dbcore/dm"
	_ "github.com/Ben-guanzhi/dbcore/mssql"
	_ "github.com/Ben-guanzhi/dbcore/mysql"
	_ "github.com/Ben-guanzhi/dbcore/postgres"
	_ "github.com/Ben-guanzhi/dbcore/sqlite"
)
