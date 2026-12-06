// Package sqlboards is the built-in "SQL boards" extension (db-dev's metrics
// boards): cards the user saves, each one statement and a way to read its
// answer as a figure; a board is a set of cards run together.
//
// Every card's statement is a read: it goes through the host's read-only
// extension query, so a board can never change data. A card that fails says
// why in its place; the rest of the board still renders.
package sqlboards

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Ben-guanzhi/host-sdk/extension"

	"github.com/Ben-guanzhi/TableProGo/extensions/hostapi"
)

// Built-in extension identity (manifest: builtin/manifests/sql-boards.json).
const (
	ID           = "com.bengz.ext.sql-boards"
	EntrypointID = "sql-boards"
	fileName     = "boards.json"
)

// Card is one saved statement and how to read its answer.
type Card struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	// ConnID is the saved connection the statement runs on; "" means the
	// connection the board is opened with.
	ConnID string `json:"connId,omitempty"`
	SQL    string `json:"sql"`
	// Type is the chart: bar / line / pie / table.
	Type string `json:"type"`
	// LabelCol and ValueCol name the answer's columns; "" takes the first two.
	LabelCol string `json:"labelCol,omitempty"`
	ValueCol string `json:"valueCol,omitempty"`
	// Agg folds several rows into one figure: sum / avg / count / max / min;
	// "" keeps the rows as they are.
	Agg string `json:"agg,omitempty"`
}

// Board is a set of cards.
type Board struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Cards []Card `json:"cards"`
}

// Point is one labelled figure of a card's answer.
type Point struct {
	Label string  `json:"label"`
	Value float64 `json:"value"`
}

// Board is the extension object.
type Boards struct {
	host hostapi.Host
}

// New builds the extension on top of the host's capabilities.
func New(host hostapi.Host) *Boards { return &Boards{host: host} }

func (b *Boards) path() string { return b.host.DataPath(ID, fileName) }

func (b *Boards) load() []Board {
	data, err := b.host.ReadFile(b.path())
	if err != nil {
		return []Board{}
	}
	var list []Board
	if json.Unmarshal(data, &list) != nil {
		return []Board{}
	}
	return list
}

func (b *Boards) save(list []Board) error {
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	return b.host.WriteFile(b.path(), data)
}

// Actions implements extension.SQLAction.
func (b *Boards) Actions() []extension.ActionDecl {
	return []extension.ActionDecl{
		{ID: "list", Title: "看板列表"},
		{ID: "save", Title: "保存看板"},
		{ID: "delete", Title: "删除看板"},
		{ID: "run", Title: "运行看板"},
	}
}

// Run implements extension.SQLAction.
//
//	list   — every board, as JSON
//	save   — Args: board (object or JSON text); a new id is given when absent
//	delete — Args: id
//	run    — Args: id, connId (default connection for cards without one)
//
// run returns one row per card: id, title, ok, error, points (JSON).
func (b *Boards) Run(ctx context.Context, action string, args map[string]any) (extension.Chunk, error) {
	switch action {
	case "list":
		rows := make([][]any, 0)
		for _, board := range b.load() {
			data, err := json.Marshal(board)
			if err != nil {
				return extension.Chunk{}, err
			}
			rows = append(rows, []any{string(data)})
		}
		return extension.Chunk{Columns: []string{"board"}, Rows: rows}, nil
	case "save":
		board, err := parseBoard(args["board"])
		if err != nil {
			return extension.Chunk{}, err
		}
		if strings.TrimSpace(board.Name) == "" {
			return extension.Chunk{}, fmt.Errorf("看板需要名称")
		}
		list := b.load()
		board.Cards = withCardIDs(board.Cards)
		if board.ID == "" {
			board.ID = newID()
			list = append(list, board)
		} else {
			replaced := false
			for i := range list {
				if list[i].ID == board.ID {
					list[i] = board
					replaced = true
					break
				}
			}
			if !replaced {
				list = append(list, board)
			}
		}
		if err := b.save(list); err != nil {
			return extension.Chunk{}, err
		}
		return chunk("board", findBoard(list, board.ID))
	case "delete":
		id, _ := args["id"].(string)
		list, kept := b.load(), []Board{}
		for _, bo := range list {
			if bo.ID != id {
				kept = append(kept, bo)
			}
		}
		if len(kept) == len(list) {
			return extension.Chunk{}, fmt.Errorf("没有 id 为 %q 的看板", id)
		}
		if err := b.save(kept); err != nil {
			return extension.Chunk{}, err
		}
		return extension.Chunk{Columns: []string{"deleted"}, Rows: [][]any{{id}}}, nil
	case "run":
		id, _ := args["id"].(string)
		board, ok := findBoardOK(b.load(), id)
		if !ok {
			return extension.Chunk{}, fmt.Errorf("没有 id 为 %q 的看板", id)
		}
		defaultConn, _ := args["connId"].(string)
		rows := make([][]any, 0, len(board.Cards))
		for _, card := range board.Cards {
			ok, msg, points := b.runCard(ctx, card, defaultConn)
			encoded, _ := json.Marshal(points)
			rows = append(rows, []any{card.ID, card.Title, ok, msg, string(encoded)})
		}
		return extension.Chunk{Columns: []string{"cardId", "title", "ok", "error", "points"}, Rows: rows}, nil
	}
	return extension.Chunk{}, fmt.Errorf("sql boards: unknown action %q", action)
}

// runCard runs one card's statement and reads its answer as points.
func (b *Boards) runCard(ctx context.Context, card Card, defaultConn string) (ok bool, msg string, points []Point) {
	connID := card.ConnID
	if connID == "" {
		connID = defaultConn
	}
	if connID == "" || strings.TrimSpace(card.SQL) == "" {
		return false, "卡片没有连接或语句", nil
	}
	res, err := b.host.Query(ctx, connID, "", card.SQL)
	if err != nil {
		return false, err.Error(), nil
	}
	points, err = readPoints(res, card)
	if err != nil {
		return false, err.Error(), nil
	}
	return true, "", points
}

// readPoints turns an answer into labelled figures by the card's settings.
func readPoints(res hostapi.ResultSet, card Card) ([]Point, error) {
	if len(res.Columns) == 0 {
		return nil, fmt.Errorf("语句没有返回列")
	}
	labelIdx, valueIdx := 0, 1
	if len(res.Columns) < 2 {
		labelIdx, valueIdx = -1, 0
	}
	if card.LabelCol != "" {
		labelIdx = indexOf(res.Columns, card.LabelCol)
		if labelIdx < 0 {
			return nil, fmt.Errorf("结果里没有列 %q", card.LabelCol)
		}
	}
	if card.ValueCol != "" {
		valueIdx = indexOf(res.Columns, card.ValueCol)
		if valueIdx < 0 {
			return nil, fmt.Errorf("结果里没有列 %q", card.ValueCol)
		}
	}
	out := []Point{}
	for _, row := range res.Rows {
		if valueIdx >= len(row) {
			continue
		}
		v, ok := asFloat(row[valueIdx])
		if !ok {
			continue // a text in the value column is not a figure
		}
		label := ""
		if labelIdx >= 0 && labelIdx < len(row) {
			label = asText(row[labelIdx])
		}
		out = append(out, Point{Label: label, Value: v})
	}
	if card.Agg != "" {
		return []Point{{Label: card.Agg, Value: fold(out, card.Agg)}}, nil
	}
	return out, nil
}

// fold applies an aggregation to the points.
func fold(points []Point, agg string) float64 {
	if len(points) == 0 {
		return 0
	}
	switch strings.ToLower(agg) {
	case "count":
		return float64(len(points))
	case "avg":
		return fold(points, "sum") / float64(len(points))
	case "max":
		return extremum(points, func(a, b float64) bool { return a > b })
	case "min":
		return extremum(points, func(a, b float64) bool { return a < b })
	case "sum", "":
		sum := 0.0
		for _, p := range points {
			sum += p.Value
		}
		return sum
	}
	return 0
}

func extremum(points []Point, better func(a, b float64) bool) float64 {
	best := points[0].Value
	for _, p := range points[1:] {
		if better(p.Value, best) {
			best = p.Value
		}
	}
	return best
}

func asFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int64:
		return float64(n), true
	case int32:
		return float64(n), true
	case int:
		return float64(n), true
	case []byte:
		return parseFloat(strings.TrimSpace(string(n)))
	case string:
		return parseFloat(strings.TrimSpace(n))
	}
	return 0, false
}

func asText(v any) string {
	switch s := v.(type) {
	case nil:
		return ""
	case string:
		return s
	case []byte:
		return string(s)
	default:
		return fmt.Sprint(s)
	}
}

func chunk(column string, v any) (extension.Chunk, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return extension.Chunk{}, err
	}
	return extension.Chunk{Columns: []string{column}, Rows: [][]any{{string(data)}}}, nil
}

func parseBoard(v any) (Board, error) {
	var data []byte
	switch d := v.(type) {
	case string:
		data = []byte(d)
	default:
		var err error
		if data, err = json.Marshal(d); err != nil {
			return Board{}, err
		}
	}
	var board Board
	if err := json.Unmarshal(data, &board); err != nil {
		return Board{}, fmt.Errorf("看板内容无法解析: %w", err)
	}
	return board, nil
}

// withCardIDs gives every card an id that lacks one.
func withCardIDs(cards []Card) []Card {
	for i := range cards {
		if cards[i].ID == "" {
			cards[i].ID = newID()
		}
	}
	return cards
}

func findBoard(list []Board, id string) Board {
	for _, bo := range list {
		if bo.ID == id {
			return bo
		}
	}
	return Board{}
}

func findBoardOK(list []Board, id string) (Board, bool) {
	for _, bo := range list {
		if bo.ID == id {
			return bo, true
		}
	}
	return Board{}, false
}

func indexOf(list []string, s string) int {
	for i, v := range list {
		if strings.EqualFold(v, s) {
			return i
		}
	}
	return -1
}

func parseFloat(s string) (float64, bool) {
	if s == "" {
		return 0, false
	}
	var f float64
	_, err := fmt.Sscanf(s, "%g", &f)
	return f, err == nil
}

func newID() string {
	var buf [6]byte
	_, _ = rand.Read(buf[:])
	return hex.EncodeToString(buf[:])
}
