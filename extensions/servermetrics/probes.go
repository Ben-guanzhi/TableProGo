package servermetrics

// probes are the board's queries, in display order. Every one is a read: the
// host's extension query refuses anything else, and a metrics board has no
// business writing. The MySQL, PostgreSQL, SQL Server and SQLite sets come
// from db-dev; Oracle is added here because this app opens Oracle and db-dev
// did not. A probe fails on its own — a missing privilege shows as the value
// of that row, not as an empty board.
var probes = []probe{
	// ---- MySQL ----
	{group: "服务器", engines: []string{"mysql"}, query: "SHOW GLOBAL STATUS LIKE 'Threads_connected'"},
	{group: "服务器", engines: []string{"mysql"}, query: "SHOW GLOBAL STATUS LIKE 'Threads_running'"},
	{group: "服务器", engines: []string{"mysql"}, query: "SHOW GLOBAL STATUS LIKE 'Questions'"},
	{group: "服务器", engines: []string{"mysql"}, query: "SHOW GLOBAL STATUS LIKE 'Slow_queries'"},
	{group: "服务器", engines: []string{"mysql"}, query: "SHOW GLOBAL STATUS LIKE 'Uptime'"},
	{group: "连接", engines: []string{"mysql"}, name: "活跃连接数", query: "SELECT COUNT(*) FROM information_schema.PROCESSLIST"},
	{group: "版本", engines: []string{"mysql"}, name: "版本", query: "SELECT VERSION()"},

	// ---- PostgreSQL ----
	{group: "会话", engines: []string{"postgresql"}, name: "当前连接数", query: "SELECT numbackends FROM pg_stat_database WHERE datname = current_database()"},
	{group: "事务", engines: []string{"postgresql"}, name: "提交数", query: "SELECT xact_commit FROM pg_stat_database WHERE datname = current_database()"},
	{group: "事务", engines: []string{"postgresql"}, name: "回滚数", query: "SELECT xact_rollback FROM pg_stat_database WHERE datname = current_database()"},
	{group: "缓存", engines: []string{"postgresql"}, name: "缓存命中率(%)", query: "SELECT CASE WHEN blks_hit+blks_read=0 THEN 0 ELSE round(100.0*blks_hit/(blks_hit+blks_read),2) END FROM pg_stat_database WHERE datname = current_database()"},
	{group: "活动", engines: []string{"postgresql"}, name: "活跃查询数", query: "SELECT count(*) FROM pg_stat_activity WHERE state='active'"},
	{group: "版本", engines: []string{"postgresql"}, name: "版本", query: "SELECT version()"},

	// ---- SQL Server ----
	{group: "连接", engines: []string{"sqlserver"}, name: "当前连接数", query: "SELECT COUNT(*) FROM sys.dm_exec_sessions WHERE is_user_process = 1"},
	{group: "活动", engines: []string{"sqlserver"}, name: "活动请求数", query: "SELECT COUNT(*) FROM sys.dm_exec_requests WHERE session_id > 50"},
	{group: "性能", engines: []string{"sqlserver"}, name: "批处理请求数/秒", query: "SELECT cntr_value FROM sys.dm_os_performance_counters WHERE counter_name = 'Batch Requests/sec'"},
	{group: "性能", engines: []string{"sqlserver"}, name: "用户连接数", query: "SELECT cntr_value FROM sys.dm_os_performance_counters WHERE counter_name = 'User Connections'"},
	{group: "版本", engines: []string{"sqlserver"}, name: "版本", query: "SELECT LEFT(@@VERSION, 60)"},

	// ---- SQLite ----
	{group: "版本", engines: []string{"sqlite"}, name: "SQLite 版本", query: "SELECT sqlite_version()"},
	{group: "存储", engines: []string{"sqlite"}, name: "页大小(字节)", query: "PRAGMA page_size"},
	{group: "存储", engines: []string{"sqlite"}, name: "总页数", query: "PRAGMA page_count"},
	{group: "存储", engines: []string{"sqlite"}, name: "空闲页数", query: "PRAGMA freelist_count"},

	// ---- Oracle ----
	{group: "会话", engines: []string{"oracle"}, name: "当前会话数", query: "SELECT COUNT(*) FROM v$session"},
	{group: "会话", engines: []string{"oracle"}, name: "活跃会话数", query: "SELECT COUNT(*) FROM v$session WHERE status = 'ACTIVE'"},
	{group: "版本", engines: []string{"oracle"}, name: "版本", query: "SELECT banner_full FROM v$version WHERE ROWNUM = 1"},
}
