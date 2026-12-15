package main

// 表触发器：列表进结构页，定义点开即看。读取面是内置扩展（触发器读取，
// entrypoint trigger-reader），方言配方在内核 sqltext。宿主这里只剩两件事：
// 结构页归一 schema 的辅助函数（函数/过程、枚举也用它），以及对扩展的委托。
// 扩展被禁用时列表为空、定义接口报 errExtensionDisabled——结构页本身不受影响。

import (
	"fmt"

	hostcatalog "github.com/Ben-guanzhi/host-sdk/catalog"
)

// resolveObjectSchema 归一 schema 级目录（触发器、函数/过程）的命名空间：
// MySQL 用库当 schema，PG 缺省 public。
func resolveObjectSchema(conn *Connection, database, schema string) string {
	if isMySQLLike(conn.Type) {
		if schema == "" {
			return database
		}
		return schema
	}
	return defaultSchema(conn.Type, schema)
}

// cellString flattens a driver cell into text (nil → empty).
func cellString(v interface{}) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case []byte:
		return string(x)
	default:
		return fmt.Sprintf("%v", x)
	}
}

// tableTriggers lists a table's triggers for the structure page. A missing or
// disabled extension yields an empty list, as a failed read always did.
func (a *App) tableTriggers(conn *Connection, database, schema, table string) []hostcatalog.TriggerInfo {
	impl, release, err := a.feature(entryTriggerRead)
	if err != nil {
		return nil
	}
	defer release()
	return impl.(triggerReaderPort).TableTriggers(conn.ID, database, schema, table)
}

// GetTriggerDefinition returns one trigger's definition text.
func (a *App) GetTriggerDefinition(connID, database, schema, trigger string) (string, error) {
	// The extension is resolved first: a disabled feature says so even when the
	// connection is also gone, because enabling it is the fix the user can act on.
	impl, release, err := a.feature(entryTriggerRead)
	if err != nil {
		return "", err
	}
	defer release()
	if _, err := a.connection(connID); err != nil {
		return "", err
	}
	return impl.(triggerReaderPort).Definition(connID, database, schema, trigger)
}
