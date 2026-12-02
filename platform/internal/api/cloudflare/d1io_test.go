package cloudflare

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestWriteDump(t *testing.T) {
	n := func(s string) json.Number { return json.Number(s) }
	query := func(sql string) ([]map[string]any, error) {
		switch {
		case strings.HasPrefix(sql, "SELECT type"):
			return []map[string]any{
				{"type": "index", "name": "t_x", "tbl_name": "t", "sql": "CREATE INDEX t_x ON t (x)"},
				{"type": "table", "name": "t", "tbl_name": "t", "sql": "CREATE TABLE t (id INTEGER PRIMARY KEY, x TEXT, b BLOB)"},
				{"type": "table", "name": "_litestream_seq", "tbl_name": "_litestream_seq", "sql": "CREATE TABLE _litestream_seq (id)"},
			}, nil
		case strings.HasPrefix(sql, "PRAGMA table_info"):
			// Out of order on purpose: the dump follows cid.
			return []map[string]any{{"cid": n("2"), "name": "b"}, {"cid": n("0"), "name": "id"}, {"cid": n("1"), "name": "x"}}, nil
		case strings.Contains(sql, "OFFSET 0"):
			return []map[string]any{{"id": n("1"), "x": "it's", "b": []any{n("0"), n("255")}}, {"id": n("2"), "x": nil, "b": nil}}, nil
		}
		return nil, nil
	}
	var out strings.Builder
	if err := writeDump(&out, query, nil, true, true); err != nil {
		t.Fatal(err)
	}
	want := `PRAGMA defer_foreign_keys=TRUE;
CREATE TABLE t (id INTEGER PRIMARY KEY, x TEXT, b BLOB);
CREATE INDEX t_x ON t (x);
INSERT INTO "t" ("id","x","b") VALUES(1,'it''s',X'00ff');
INSERT INTO "t" ("id","x","b") VALUES(2,NULL,NULL);
`
	if out.String() != want {
		t.Fatalf("dump:\n%s\nwant:\n%s", out.String(), want)
	}
}

func TestInZone(t *testing.T) {
	if !inZone("play.example.com", zoneID("example.com")) || !inZone("example.com", zoneID("example.com")) {
		t.Fatal("hostnames in the zone not matched")
	}
	if inZone("example.org", zoneID("example.com")) {
		t.Fatal("hostname outside the zone matched")
	}
}
