// Package d1sql binds D1 query parameters into SQL text and writes SQL
// literals. celld's `d1 execute` takes SQL only, so parameters (`?` and
// `?NNN`, the forms D1 accepts) are inlined as properly quoted literals.
package d1sql

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Literal renders a JSON-decoded value as an SQLite literal.
func Literal(v any) (string, error) {
	switch x := v.(type) {
	case nil:
		return "NULL", nil
	case bool:
		if x {
			return "1", nil
		}
		return "0", nil
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return "", fmt.Errorf("%v isn't a number SQLite can store", x)
		}
		if x == math.Trunc(x) && math.Abs(x) < 1<<53 {
			return strconv.FormatInt(int64(x), 10), nil
		}
		return strconv.FormatFloat(x, 'g', -1, 64), nil
	case json.Number:
		if _, err := strconv.ParseFloat(string(x), 64); err != nil {
			return "", fmt.Errorf("%q isn't a number", x)
		}
		return string(x), nil
	case int:
		return strconv.Itoa(x), nil
	case int64:
		return strconv.FormatInt(x, 10), nil
	case string:
		if strings.ContainsRune(x, 0) {
			return "", fmt.Errorf("text values can't contain NUL characters")
		}
		return "'" + strings.ReplaceAll(x, "'", "''") + "'", nil
	case []byte:
		return "X'" + hex.EncodeToString(x) + "'", nil
	case []any:
		// D1 takes an array of byte values as a BLOB.
		b := make([]byte, len(x))
		for i, e := range x {
			n, ok := e.(float64)
			if num, isNum := e.(json.Number); isNum {
				f, err := num.Float64()
				n, ok = f, err == nil
			}
			if !ok || n < 0 || n > 255 || n != math.Trunc(n) {
				return "", fmt.Errorf("an array parameter must hold byte values (0-255)")
			}
			b[i] = byte(n)
		}
		return "X'" + hex.EncodeToString(b) + "'", nil
	case map[string]any:
		j, err := json.Marshal(x)
		if err != nil {
			return "", err
		}
		return Literal(string(j))
	default:
		return "", fmt.Errorf("unsupported parameter type %T", v)
	}
}

// Bind replaces the `?` and `?NNN` placeholders in sql with params.
// Placeholders inside string literals, quoted identifiers and comments are
// left alone.
func Bind(sql string, params []any) (string, error) {
	if len(params) == 0 {
		return sql, nil
	}
	lits := make([]string, len(params))
	for i, p := range params {
		l, err := Literal(p)
		if err != nil {
			return "", fmt.Errorf("parameter %d: %w", i+1, err)
		}
		lits[i] = l
	}
	var b strings.Builder
	// As in SQLite, an anonymous ? is numbered one past the highest
	// parameter used so far.
	used := 0
	err := scan(sql, func(chunk string, kind int) error {
		if kind != placeholder {
			b.WriteString(chunk)
			return nil
		}
		idx := used
		if len(chunk) > 1 {
			n, err := strconv.Atoi(chunk[1:])
			if err != nil || n < 1 {
				return fmt.Errorf("bad placeholder %s", chunk)
			}
			idx = n - 1
		}
		if idx >= len(lits) {
			return fmt.Errorf("the SQL needs parameter %d, but %d were given", idx+1, len(lits))
		}
		used = max(used, idx+1)
		b.WriteString(lits[idx])
		return nil
	})
	if err != nil {
		return "", err
	}
	if used < len(params) {
		return "", fmt.Errorf("%d parameters were given, but the SQL uses %d", len(params), used)
	}
	return b.String(), nil
}

// Statements counts the statements in sql (semicolon-terminated, with a
// final unterminated one counted too), ignoring semicolons in literals and
// comments.
func Statements(sql string) int {
	n, pending := 0, false
	_ = scan(sql, func(chunk string, kind int) error {
		if kind != plain {
			pending = true
			return nil
		}
		for _, r := range chunk {
			switch {
			case r == ';':
				if pending {
					n++
				}
				pending = false
			case !strings.ContainsRune(" \t\r\n", r):
				pending = true
			}
		}
		return nil
	})
	if pending {
		n++
	}
	return n
}

const (
	plain = iota
	placeholder
	quoted // a string literal or quoted identifier
)

// scan splits sql into plain text, placeholders and quoted parts. Comments
// become a single space.
func scan(sql string, emit func(chunk string, kind int) error) error {
	start := 0
	flush := func(i int) error {
		if i > start {
			return emit(sql[start:i], plain)
		}
		return nil
	}
	for i := 0; i < len(sql); {
		c := sql[i]
		switch {
		case c == '\'' || c == '"' || c == '`' || c == '[':
			if err := flush(i); err != nil {
				return err
			}
			end := c
			if c == '[' {
				end = ']'
			}
			j := i + 1
			for j < len(sql) {
				if sql[j] == end {
					if end != ']' && j+1 < len(sql) && sql[j+1] == end {
						j += 2 // doubled quote
						continue
					}
					break
				}
				j++
			}
			if j >= len(sql) {
				return fmt.Errorf("unterminated %c in SQL", c)
			}
			if err := emit(sql[i:j+1], quoted); err != nil {
				return err
			}
			i = j + 1
			start = i
		case c == '-' && i+1 < len(sql) && sql[i+1] == '-':
			if err := flush(i); err != nil {
				return err
			}
			j := strings.IndexByte(sql[i:], '\n')
			if j < 0 {
				j = len(sql) - i
			}
			if err := emit(" ", plain); err != nil {
				return err
			}
			i += j
			start = i
		case c == '/' && i+1 < len(sql) && sql[i+1] == '*':
			if err := flush(i); err != nil {
				return err
			}
			j := strings.Index(sql[i+2:], "*/")
			if j < 0 {
				return fmt.Errorf("unterminated /* comment in SQL")
			}
			if err := emit(" ", plain); err != nil {
				return err
			}
			i += j + 4
			start = i
		case c == '?':
			if err := flush(i); err != nil {
				return err
			}
			j := i + 1
			for j < len(sql) && sql[j] >= '0' && sql[j] <= '9' {
				j++
			}
			if err := emit(sql[i:j], placeholder); err != nil {
				return err
			}
			i = j
			start = i
		default:
			i++
		}
	}
	return flush(len(sql))
}

// Ident quotes an identifier.
func Ident(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}
