package d1sql

import (
	"encoding/json"
	"testing"
)

func TestBind(t *testing.T) {
	cases := []struct {
		sql    string
		params []any
		want   string
	}{
		{"SELECT * FROM t WHERE a = ? AND b = ?", []any{"it's", 3.0}, "SELECT * FROM t WHERE a = 'it''s' AND b = 3"},
		{"SELECT '?', \"?\", ? -- ?\n, ?", []any{nil, true}, "SELECT '?', \"?\", NULL  \n, 1"},
		{"INSERT INTO t VALUES (?2, ?1, ?)", []any{"a", 1.5, nil}, "INSERT INTO t VALUES (1.5, 'a', NULL)"},
		{"SELECT ? /* ? */", []any{[]any{1.0, 255.0}}, "SELECT X'01ff'  "},
		{"SELECT ?", []any{map[string]any{"k": "v"}}, `SELECT '{"k":"v"}'`},
		{"SELECT ?, ?", []any{json.Number("9007199254740993"), []any{json.Number("16")}}, "SELECT 9007199254740993, X'10'"},
	}
	for _, c := range cases {
		got, err := Bind(c.sql, c.params)
		if err != nil || got != c.want {
			t.Errorf("Bind(%q) = %q, %v; want %q", c.sql, got, err, c.want)
		}
	}
	for _, bad := range []struct {
		sql    string
		params []any
	}{
		{"SELECT ?, ?", []any{1.0}},
		{"SELECT ?", []any{1.0, 2.0}},
		{"SELECT 'unterminated ?", []any{1.0}},
		{"SELECT ?", []any{"nul\x00"}},
	} {
		if _, err := Bind(bad.sql, bad.params); err == nil {
			t.Errorf("Bind(%q, %v) should fail", bad.sql, bad.params)
		}
	}
}

func TestStatements(t *testing.T) {
	for sql, want := range map[string]int{
		"SELECT 1; SELECT 2;":                 2,
		"SELECT 1; SELECT ';'":                2,
		"CREATE TABLE a (x); -- trailing;\n ": 1,
		"  ;; ":                               0,
		"INSERT INTO t VALUES (?)":            1,
	} {
		if got := Statements(sql); got != want {
			t.Errorf("Statements(%q) = %d, want %d", sql, got, want)
		}
	}
}
