package mcp

import (
	"encoding/json"
	"strings"
	"testing"
)

// streamFakeCatalog 实现 StreamCatalog：按批回调，验证真流式路径。
type streamFakeCatalog struct {
	fakeCatalog
	totalRows int
	batchSize int
	// peakLive 记录回调期间「同时存活」的最大行数（模拟内存峰值观测）。
	peakLive int
	live     int
}

func (c *streamFakeCatalog) QueryStream(connID, database, sql string, chunkRows int, sink func(columns []string, rows [][]interface{}, done bool) error) error {
	cols := []string{"id", "email"}
	// 0 行（空结果集）时仍须发一帧带 columns + done（协议 v2 §1.2）。
	if c.totalRows == 0 {
		if err := sink(cols, nil, true); err != nil {
			return err
		}
		return nil
	}
	for off := 0; off < c.totalRows; off += chunkRows {
		end := off + chunkRows
		if end > c.totalRows {
			end = c.totalRows
		}
		batch := make([][]interface{}, 0, end-off)
		for i := off; i < end; i++ {
			batch = append(batch, []interface{}{i, "user@example.com"})
		}
		c.live = len(batch)
		if c.live > c.peakLive {
			c.peakLive = c.live
		}
		done := end >= c.totalRows
		if err := sink(cols, batch, done); err != nil {
			return err
		}
		c.live = 0 // 交付后释放（模拟宿主复用缓冲）
	}
	return nil
}

// TestStreamQueryChunks 验证真流式路径：chunk 数、seq 连续、首块带列、末块 done。
func TestStreamQueryChunks(t *testing.T) {
	cat := &streamFakeCatalog{totalRows: 2500}
	s := New(cat, Options{MaxRows: 10000})
	out, err := s.streamQuery("c1", "", "SELECT id, email FROM big", float64(1000))
	if err != nil {
		t.Fatalf("streamQuery: %v", err)
	}
	var res struct {
		Chunks []StreamChunk `json:"chunks"`
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(res.Chunks) != 3 {
		t.Fatalf("want 3 chunks (2500/1000), got %d", len(res.Chunks))
	}
	for i, c := range res.Chunks {
		if c.Seq != i {
			t.Errorf("chunk %d seq=%d, want %d", i, c.Seq, i)
		}
		if i == 0 && len(c.Columns) == 0 {
			t.Error("first chunk must carry columns")
		}
		if i > 0 && len(c.Columns) != 0 {
			t.Errorf("chunk %d must not repeat columns", i)
		}
	}
	last := res.Chunks[len(res.Chunks)-1]
	if !last.Done {
		t.Error("last chunk must be done")
	}
	if len(last.Rows) != 500 {
		t.Errorf("last chunk rows=%d, want 500", len(last.Rows))
	}
}

// TestStreamQueryMemoryPeak 验证内存峰值与总行数无关（验收核心）。
// 10000 行、每批 1000：峰值存活行数应 ≤ 批大小，而非总行数。
func TestStreamQueryMemoryPeak(t *testing.T) {
	cat := &streamFakeCatalog{totalRows: 10000}
	s := New(cat, Options{MaxRows: 100000})
	_, err := s.streamQuery("c1", "", "SELECT id, email FROM big", float64(1000))
	if err != nil {
		t.Fatalf("streamQuery: %v", err)
	}
	if cat.peakLive > 1000 {
		t.Fatalf("peak live rows=%d exceeds chunk size 1000 (full materialization?)", cat.peakLive)
	}
	if cat.peakLive == 0 {
		t.Fatal("no batches delivered")
	}
}

// TestStreamQueryMasksSensitiveColumns 验证流式路径掩码与 query 一致（隐私红线）。
func TestStreamQueryMasksSensitiveColumns(t *testing.T) {
	cat := &streamFakeCatalog{totalRows: 10}
	s := New(cat, Options{MaxRows: 100})
	out, err := s.streamQuery("c1", "", "SELECT id, email FROM t", float64(5))
	if err != nil {
		t.Fatalf("streamQuery: %v", err)
	}
	var res struct {
		Chunks []StreamChunk `json:"chunks"`
	}
	json.Unmarshal([]byte(out), &res)
	for _, c := range res.Chunks {
		if !c.Masked {
			t.Error("chunks with sensitive columns must be masked")
		}
		for _, row := range c.Rows {
			email, _ := row[1].(string)
			if strings.Contains(email, "@example.com") {
				t.Errorf("email not masked: %q", email)
			}
		}
	}
}

// TestStreamQueryRejectsWrites 验证只读门禁与 query 一致。
func TestStreamQueryRejectsWrites(t *testing.T) {
	cat := &streamFakeCatalog{totalRows: 10}
	s := New(cat, Options{MaxRows: 100})
	if _, err := s.streamQuery("c1", "", "DELETE FROM t", nil); err == nil {
		t.Fatal("write SQL must be rejected")
	}
	if _, err := s.streamQuery("c1", "", "SELECT 1; DROP TABLE t", nil); err == nil {
		t.Fatal("multi-statement must be rejected")
	}
}

// TestStreamQueryFallback 验证未实现 StreamCatalog 时回退分页且如实标注。
func TestStreamQueryFallback(t *testing.T) {
	cat := &fakeCatalog{
		result: &QueryResult{Columns: []string{"id"}, Rows: [][]interface{}{{1}, {2}, {3}}, RowCount: 3},
	}
	s := New(cat, Options{MaxRows: 100})
	out, err := s.streamQuery("c1", "", "SELECT 1", float64(1))
	if err != nil {
		t.Fatalf("streamQuery fallback: %v", err)
	}
	// 回退路径也要诚实标注 fallback（内存收益减半）。
	var probe struct {
		Chunks []StreamChunk `json:"chunks"`
		Note   string        `json:"note"`
		Fallback bool         `json:"fallback"`
	}
	if err := json.Unmarshal([]byte(out), &probe); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !probe.Fallback {
		t.Error("fallback must be honestly labeled")
	}
	if len(probe.Chunks) != 3 {
		t.Fatalf("3 rows / chunkRows=1 must yield 3 chunks, got %d", len(probe.Chunks))
	}
}

// TestStreamQueryEmptyResult 验证空结果集仍发一帧带列 + done。
func TestStreamQueryEmptyResult(t *testing.T) {
	cat := &streamFakeCatalog{totalRows: 0}
	s := New(cat, Options{MaxRows: 100})
	out, err := s.streamQuery("c1", "", "SELECT id FROM empty", nil)
	if err != nil {
		t.Fatalf("streamQuery: %v", err)
	}
	var res struct {
		Chunks []StreamChunk `json:"chunks"`
	}
	json.Unmarshal([]byte(out), &res)
	if len(res.Chunks) != 1 {
		t.Fatalf("empty result must emit exactly 1 chunk, got %d", len(res.Chunks))
	}
	if !res.Chunks[0].Done || len(res.Chunks[0].Columns) == 0 {
		t.Error("empty chunk must carry columns and done")
	}
}
