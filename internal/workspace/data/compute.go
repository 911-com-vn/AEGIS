package data

import (
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// SeqFunc returns the next deterministic sequence number for an auto_id field.
type SeqFunc func(tableID, fieldID string) int64

// ComputeDeterministic computes all formula|lookup|rollup|user|auto_id fields
// for one record using only in-memory data (0 tokens, no network, no AI).
func ComputeDeterministic(fields []Field, rec Record, allRecords []Record, seq SeqFunc) map[string]any {
	out := map[string]any{}
	byID := make(map[string]Record, len(allRecords))
	for _, r := range allRecords {
		byID[r.ID] = r
	}
	// Deterministic field order: sorted by name so evaluation is stable.
	sorted := append([]Field(nil), fields...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Name < sorted[j].Name })
	// Two passes let formula fields reference previously-computed deterministic fields.
	effective := make(map[string]any, len(rec.Data))
	for k, v := range rec.Data {
		effective[k] = v
	}
	done := map[string]bool{}
	for pass := 0; pass < 2; pass++ {
		for _, f := range sorted {
			if !IsDeterministicType(f.FieldType) {
				continue
			}
			// auto_id has a side effect (sequence); compute exactly once.
			if f.FieldType == "auto_id" && done[f.Name] {
				continue
			}
			var val any
			switch f.FieldType {
			case "formula":
				val = evalFormula(stringConfig(f.Config, "expr"), effective)
			case "lookup":
				val = evalLookup(f, effective, byID)
			case "rollup":
				val = evalRollup(f, effective, byID)
			case "user":
				val = evalUser(f, rec, effective)
			case "auto_id":
				prefix, _ := f.Config["prefix"].(string)
				if prefix == "" {
					prefix = "AUTO-"
				}
				width := intConfig(f.Config, "width", 6)
				if width < 1 || width > 20 {
					width = 6
				}
				var n int64 = 1
				if seq != nil {
					n = seq(rec.TableID, f.ID)
				}
				val = prefix + padInt(n, width)
			}
			if val != nil {
				effective[f.Name] = val
				out[f.Name] = val
				done[f.Name] = true
			}
		}
	}
	return out
}

func stringConfig(cfg map[string]any, key string) string {
	v, _ := cfg[key].(string)
	return v
}

func intConfig(cfg map[string]any, key string, def int) int {
	switch v := cfg[key].(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	default:
		return def
	}
}

func padInt(n int64, width int) string {
	s := strconv.FormatInt(n, 10)
	if len(s) >= width {
		return s
	}
	return strings.Repeat("0", width-len(s)) + s
}

func linkedIDs(data map[string]any, field string) []string {
	raw, ok := data[field]
	if !ok || raw == nil {
		return nil
	}
	switch v := raw.(type) {
	case string:
		if v == "" {
			return nil
		}
		return []string{v}
	case []string:
		return v
	case []any:
		out := []string{}
		for _, item := range v {
			if s, ok := item.(string); ok && s != "" {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func evalLookup(f Field, effective map[string]any, byID map[string]Record) any {
	linkField := stringConfig(f.Config, "link_field")
	targetField := stringConfig(f.Config, "target_field")
	if linkField == "" || targetField == "" {
		return nil
	}
	for _, id := range linkedIDs(effective, linkField) {
		if linked, ok := byID[id]; ok {
			if val, ok := linked.Data[targetField]; ok {
				return val
			}
		}
	}
	return nil
}

func evalRollup(f Field, effective map[string]any, byID map[string]Record) any {
	linkField := stringConfig(f.Config, "link_field")
	targetField := stringConfig(f.Config, "target_field")
	agg := stringConfig(f.Config, "agg")
	if agg == "" {
		agg = "count"
	}
	ids := linkedIDs(effective, linkField)
	if agg == "count" {
		return float64(len(ids))
	}
	vals := []float64{}
	strs := []string{}
	for _, id := range ids {
		linked, ok := byID[id]
		if !ok {
			continue
		}
		raw := linked.Data[targetField]
		if raw == nil {
			continue
		}
		if num, ok := toFloat(raw); ok {
			vals = append(vals, num)
		}
		if s, ok := raw.(string); ok {
			strs = append(strs, s)
		}
	}
	if agg == "concat" {
		sort.Strings(strs)
		return strings.Join(strs, ",")
	}
	if len(vals) == 0 {
		return float64(0)
	}
	switch agg {
	case "sum", "avg", "min", "max":
		total, lo, hi := 0.0, vals[0], vals[0]
		for _, v := range vals {
			total += v
			if v < lo {
				lo = v
			}
			if v > hi {
				hi = v
			}
		}
		switch agg {
		case "sum":
			return total
		case "avg":
			return total / float64(len(vals))
		case "min":
			return lo
		case "max":
			return hi
		}
	}
	return float64(0)
}

func evalUser(f Field, rec Record, effective map[string]any) any {
	src := stringConfig(f.Config, "source")
	switch src {
	case "", "created_by":
		return rec.CreatedBy
	case "updated_by":
		return rec.UpdatedBy
	case "assigned_to":
		return effective["assigned_to"]
	default:
		if strings.HasPrefix(src, "data.") {
			return effective[strings.TrimPrefix(src, "data.")]
		}
		return effective[src]
	}
}

func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, !math.IsNaN(n) && !math.IsInf(n, 0)
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	default:
		return 0, false
	}
}

// ---- safe deterministic arithmetic expression evaluator -------------------
// Grammar: expr := term (('+'|'-') term)*
//          term := factor (('*'|'/') factor)*
//          factor := NUMBER | IDENT | FUNC '(' args ')' | '(' expr ')' | '-' factor
// No eval, no arbitrary code execution.

type exprParser struct {
	tokens []string
	pos    int
	data   map[string]any
}

func tokenizeExpr(s string) []string {
	out := []string{}
	for i := 0; i < len(s); {
		c := s[i]
		if unicode.IsSpace(rune(c)) {
			i++
			continue
		}
		if c >= '0' && c <= '9' || c == '.' {
			j := i
			for j < len(s) && ((s[j] >= '0' && s[j] <= '9') || s[j] == '.') {
				j++
			}
			out = append(out, s[i:j])
			i = j
			continue
		}
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_' {
			j := i
			for j < len(s) && ((s[j] >= 'a' && s[j] <= 'z') || (s[j] >= 'A' && s[j] <= 'Z') ||
				(s[j] >= '0' && s[j] <= '9') || s[j] == '_') {
				j++
			}
			out = append(out, s[i:j])
			i = j
			continue
		}
		out = append(out, string(c))
		i++
	}
	return out
}

func evalFormula(expr string, data map[string]any) any {
	if strings.TrimSpace(expr) == "" {
		return nil
	}
	p := &exprParser{tokens: tokenizeExpr(expr), data: data}
	v, ok := p.parseExpr()
	if !ok || p.pos != len(p.tokens) || math.IsNaN(v) || math.IsInf(v, 0) {
		return float64(0)
	}
	return v
}

func (p *exprParser) peek() string {
	if p.pos >= len(p.tokens) {
		return ""
	}
	return p.tokens[p.pos]
}

func (p *exprParser) parseExpr() (float64, bool) {
	v, ok := p.parseTerm()
	if !ok {
		return 0, false
	}
	for {
		op := p.peek()
		if op != "+" && op != "-" {
			return v, true
		}
		p.pos++
		rhs, ok := p.parseTerm()
		if !ok {
			return 0, false
		}
		if op == "+" {
			v += rhs
		} else {
			v -= rhs
		}
	}
}

func (p *exprParser) parseTerm() (float64, bool) {
	v, ok := p.parseFactor()
	if !ok {
		return 0, false
	}
	for {
		op := p.peek()
		if op != "*" && op != "/" {
			return v, true
		}
		p.pos++
		rhs, ok := p.parseFactor()
		if !ok {
			return 0, false
		}
		if op == "*" {
			v *= rhs
		} else {
			if rhs == 0 {
				return 0, false
			}
			v /= rhs
		}
	}
}

func (p *exprParser) parseFactor() (float64, bool) {
	tok := p.peek()
	if tok == "" {
		return 0, false
	}
	if tok == "-" {
		p.pos++
		v, ok := p.parseFactor()
		return -v, ok
	}
	if tok == "(" {
		p.pos++
		v, ok := p.parseExpr()
		if !ok || p.peek() != ")" {
			return 0, false
		}
		p.pos++
		return v, true
	}
	if f, err := strconv.ParseFloat(tok, 64); err == nil {
		p.pos++
		return f, true
	}
	// Function call: round|abs|min|max|sum (args)
	if p.pos+1 < len(p.tokens) && p.tokens[p.pos+1] == "(" {
		name := tok
		p.pos += 2
		args := []float64{}
		if p.peek() != ")" {
			for {
				v, ok := p.parseExpr()
				if !ok {
					return 0, false
				}
				args = append(args, v)
				if p.peek() == "," {
					p.pos++
					continue
				}
				break
			}
		}
		if p.peek() != ")" {
			return 0, false
		}
		p.pos++
		switch name {
		case "round":
			if len(args) != 1 {
				return 0, false
			}
			return math.Round(args[0]), true
		case "abs":
			if len(args) != 1 {
				return 0, false
			}
			return math.Abs(args[0]), true
		case "min", "max", "sum":
			if len(args) == 0 {
				return 0, false
			}
			acc := args[0]
			for _, a := range args[1:] {
				switch name {
				case "min":
					if a < acc {
						acc = a
					}
				case "max":
					if a > acc {
						acc = a
					}
				case "sum":
					acc += a
				}
			}
			return acc, true
		default:
			return 0, false
		}
	}
	// Field reference (identifier).
	p.pos++
	if v, ok := toFloat(p.data[tok]); ok {
		return v, true
	}
	return 0, true // missing field deterministically evaluates to 0
}
