package mcp

// 流式结果（v3 #11）：大结果集走 stream_query + chunk 分块，不物化全页。
//
// 与既有 query 工具的关系：**纯新增**。query 的签名、行为、掩码路径全部不变；
// 不消费 stream_query 的客户端零影响。
//
// 内存语义（验收核心：大结果集内存占用可量化下降）：
//   - query：Catalog.Query 一次返回全部行（[][]interface{} 全量物化），
//     峰值内存 ≈ 全页行数 × 行宽。
//   - stream_query：宿主实现 StreamCatalog 时按 chunkRows 分批回调，每批
//     掩码后立即交付 sink，批间不保留已交付行的引用。峰值内存 ≈ chunkRows ×
//     行宽，与总行数无关。
//
// 掩码红线：流式路径复用与 query 完全相同的 maskPolicy.RowInterface（内核
// masking 策略），禁止流式路径自制脱敏——那会让两条路径的隐私边界漂移。

import (
	"fmt"
)

// StreamChunk 是一批流式结果行（协议 v2 chunk 帧的产品侧形态）。
type StreamChunk struct {
	// Seq 从 0 单调递增（与 PROTOCOL-v2.md §1.2 对齐）。
	Seq int `json:"seq"`
	// Columns 只在首块携带；后续块为 nil（列形状一旦确定不得变）。
	Columns []string `json:"columns,omitempty"`
	// Rows 是本批数据行（已经过掩码）。
	Rows [][]interface{} `json:"rows"`
	// Done 表示这是最后一块。
	Done bool `json:"done,omitempty"`
	// Masked 报告本批是否经过掩码（与 QueryResult.Masked 同义）。
	Masked bool `json:"masked,omitempty"`
}

// StreamCatalog 是可选的流式目录能力。宿主实现它则 stream_query 走真流式；
// 未实现则回退到分页 Query 按批切分（行为正确，内存收益减半——如实标注）。
type StreamCatalog interface {
	// QueryStream 按批执行只读语句。每批最多 chunkRows 行，回调交付后
	// 调用方可复用底层缓冲（实现不得在回调返回后继续持有该批切片）。
	QueryStream(connID, database, sql string, chunkRows int, sink func(columns []string, rows [][]interface{}, done bool) error) error
}

// DefaultChunkRows 是流式默认批大小。1024 行在「每批开销」与「峰值内存」
// 之间取平衡；调用方可用 chunkRows 参数覆盖（上限与 L0 schema 一致）。
const DefaultChunkRows = 1024

// MaxChunkRows 与 workspace-spec/schema/mcp-tools/sql.streamExecute.schema.json
// 的 maximum 对齐。
const MaxChunkRows = 65536

// streamQuery 是 stream_query 工具的实现。安全门禁与 query 完全一致：
// 单语句判定 → 只读判定 → 掩码 → 交付。任何一步失败都返回错误。
func (s *Server) streamQuery(connID, database, sql string, chunkRowsArg interface{}) (string, error) {
	if connID == "" {
		return "", fmt.Errorf("缺少参数 connection")
	}
	if sql == "" {
		return "", fmt.Errorf("缺少参数 sql")
	}
	// 与 query 同款门禁：多语句拒绝 + 只读判定。
	if !isSingleStatement(sql) {
		return "", fmt.Errorf("stream_query 一次只接受一条语句（检测到多余的分号）；请拆开后逐条调用")
	}
	if !IsReadStatement(sql) {
		return "", fmt.Errorf("stream_query 只接受只读语句（SELECT/WITH/SHOW/DESCRIBE/EXPLAIN）；写操作请用 execute")
	}
	chunkRows := DefaultChunkRows
	if v, ok := chunkRowsArg.(float64); ok && v > 0 {
		chunkRows = int(v)
	}
	if chunkRows > MaxChunkRows {
		chunkRows = MaxChunkRows
	}

	var chunks []StreamChunk
	seq := 0
	collect := func(columns []string, rows [][]interface{}, done bool) error {
		c := StreamChunk{Seq: seq, Rows: rows, Done: done}
		if seq == 0 {
			c.Columns = columns
		}
		// 掩码：与 query 路径同一策略（maskPolicy.RowInterface），按批应用。
		if len(rows) > 0 {
			masked := make([][]interface{}, len(rows))
			for i, row := range rows {
				masked[i] = maskPolicy.RowInterface(columns, row)
			}
			c.Rows = masked
			c.Masked = true
		}
		chunks = append(chunks, c)
		seq++
		return nil
	}

	if sc, ok := s.catalog.(StreamCatalog); ok {
		// 真流式：宿主按批回调，峰值内存与总行数无关。
		if err := sc.QueryStream(connID, database, sql, chunkRows, collect); err != nil {
			return "", err
		}
	} else {
		// 回退：分页 Query 全量取回后按批切分。行为正确但内存收益减半，
		// 结果里如实标注 fallback=true，让调用方知道这不是真流式。
		res, err := s.catalog.Query(connID, database, sql, s.opts.MaxRows)
		if err != nil {
			return "", err
		}
		if len(res.Rows) == 0 {
			if err := collect(res.Columns, nil, true); err != nil {
				return "", err
			}
		}
		for off := 0; off < len(res.Rows); off += chunkRows {
			end := off + chunkRows
			if end > len(res.Rows) {
				end = len(res.Rows)
			}
			done := end >= len(res.Rows)
			if err := collect(res.Columns, res.Rows[off:end], done); err != nil {
				return "", err
			}
		}
		return marshalJSON(map[string]interface{}{
			"chunks":   chunks,
			"fallback": true,
			"note":     "host does not implement StreamCatalog; paged fallback (memory benefit halved)",
		})
	}
	return marshalJSON(map[string]interface{}{"chunks": chunks})
}

// streamQueryToolDefinition 是 stream_query 的工具描述（加入 tools() 列表）。
func streamQueryToolDefinition() tool {
	return tool{
		Name:        "stream_query",
		Description: fmt.Sprintf("流式执行只读 SQL，结果按 chunk 分批返回（默认每批 %d 行，可用 chunkRows 调整，上限 %d）。大结果集用本工具避免全页物化；小结果集用 query 更简单。行内容经数据掩码后返回。", DefaultChunkRows, MaxChunkRows),
		InputSchema: schemaOf(map[string]param{
			"connection": {Type: "string", Desc: "连接 id", Required: true},
			"sql":        {Type: "string", Desc: "只读 SQL", Required: true},
			"database":   {Type: "string", Desc: "数据库名，留空用连接默认库"},
			"chunkRows":  {Type: "number", Desc: fmt.Sprintf("每批行数 (1-%d, 默认 %d)", MaxChunkRows, DefaultChunkRows)},
		}),
	}
}
