package knowledge

import (
	"fmt"
	"strings"
)

// DF-08: Automatic metadata filtering with typed operator alias normalization
// (inspired by Dify knowledge_retrieval_v2/automatic_metadata_filter.py).

type MetadataFieldType string

const (
	FieldTypeString MetadataFieldType = "string"
	FieldTypeNumber MetadataFieldType = "number"
	FieldTypeTime   MetadataFieldType = "time"
)

// MetadataCondition is one normalized JSONB predicate against an allowlisted catalog field.
type MetadataCondition struct {
	Field    string `json:"field"`
	Operator string `json:"operator"`
	Value    any    `json:"value,omitempty"`
}

var operatorAliases = map[MetadataFieldType]map[string]string{
	FieldTypeNumber: {
		"=": "=", "==": "=", "is": "=",
		"≠": "≠", "!=": "≠", "is not": "≠",
		">": ">", "<": "<",
		"≥": "≥", ">=": "≥",
		"≤": "≤", "<=": "≤",
		"empty": "empty", "not empty": "not empty",
	},
	FieldTypeString: {
		"contains": "contains", "not contains": "not contains",
		"start with": "start with", "end with": "end with",
		"is": "is", "=": "is", "==": "is",
		"is not": "is not", "≠": "is not", "!=": "is not",
		"empty": "empty", "not empty": "not empty",
		"in": "in", "not in": "not in",
	},
	FieldTypeTime: {
		"is": "is", "=": "is", "==": "is",
		"before": "before", "<": "before", "≤": "before", "<=": "before",
		"after": "after", ">": "after", "≥": "after", ">=": "after",
		"empty": "empty", "not empty": "not empty",
	},
}

// NormalizeMetadataConditions validates field names against catalog and
// normalizes comparison operator aliases per field type. Unknown fields or
// ambiguous operators fail closed with an error.
func NormalizeMetadataConditions(conds []MetadataCondition, catalog map[string]MetadataFieldType) ([]MetadataCondition, error) {
	out := make([]MetadataCondition, 0, len(conds))
	for _, c := range conds {
		field := strings.TrimSpace(c.Field)
		ft, ok := catalog[field]
		if !ok {
			return nil, fmt.Errorf("metadata filter: unknown field %q", field)
		}
		rawOp := strings.ToLower(strings.TrimSpace(c.Operator))
		canon, ok := operatorAliases[ft][rawOp]
		if !ok {
			return nil, fmt.Errorf("metadata filter: unsupported operator %q for field %q (%s)", c.Operator, field, ft)
		}
		out = append(out, MetadataCondition{Field: field, Operator: canon, Value: c.Value})
	}
	return out, nil
}

// BuildMetadataSQL compiles normalized conditions into parameterized Postgres
// JSONB SQL predicates starting at placeholder index startArg.
func BuildMetadataSQL(conds []MetadataCondition, catalog map[string]MetadataFieldType, startArg int) (string, []any, error) {
	norm, err := NormalizeMetadataConditions(conds, catalog)
	if err != nil {
		return "", nil, err
	}
	if len(norm) == 0 {
		return "", nil, nil
	}
	clauses := make([]string, 0, len(norm))
	args := make([]any, 0, len(norm)*2)
	argIdx := startArg

	for _, c := range norm {
		ft := catalog[c.Field]
		keyPH := fmt.Sprintf("$%d", argIdx)
		args = append(args, c.Field)
		argIdx++

		switch c.Operator {
		case "empty":
			clauses = append(clauses, fmt.Sprintf("(NOT (metadata ? %s) OR coalesce(metadata->>%s, '') = '')", keyPH, keyPH))
			continue
		case "not empty":
			clauses = append(clauses, fmt.Sprintf("(metadata ? %s AND coalesce(metadata->>%s, '') <> '')", keyPH, keyPH))
			continue
		}

		valPH := fmt.Sprintf("$%d", argIdx)
		args = append(args, c.Value)
		argIdx++

		switch ft {
		case FieldTypeString:
			switch c.Operator {
			case "is":
				clauses = append(clauses, fmt.Sprintf("(metadata->>%s = %s::text)", keyPH, valPH))
			case "is not":
				clauses = append(clauses, fmt.Sprintf("(coalesce(metadata->>%s, '') <> %s::text)", keyPH, valPH))
			case "contains":
				clauses = append(clauses, fmt.Sprintf("(metadata->>%s ILIKE '%%' || %s::text || '%%')", keyPH, valPH))
			case "not contains":
				clauses = append(clauses, fmt.Sprintf("(coalesce(metadata->>%s, '') NOT ILIKE '%%' || %s::text || '%%')", keyPH, valPH))
			case "start with":
				clauses = append(clauses, fmt.Sprintf("(metadata->>%s ILIKE %s::text || '%%')", keyPH, valPH))
			case "end with":
				clauses = append(clauses, fmt.Sprintf("(metadata->>%s ILIKE '%%' || %s::text)", keyPH, valPH))
			case "in":
				clauses = append(clauses, fmt.Sprintf("(metadata->>%s = ANY(%s::text[]))", keyPH, valPH))
			case "not in":
				clauses = append(clauses, fmt.Sprintf("(NOT (coalesce(metadata->>%s, '') = ANY(%s::text[])))", keyPH, valPH))
			}
		case FieldTypeNumber:
			sqlOp := map[string]string{"=": "=", "≠": "<>", ">": ">", "<": "<", "≥": ">=", "≤": "<="}[c.Operator]
			clauses = append(clauses, fmt.Sprintf("((metadata->>%s)::double precision %s %s::double precision)", keyPH, sqlOp, valPH))
		case FieldTypeTime:
			sqlOp := map[string]string{"is": "=", "before": "<=", "after": ">="}[c.Operator]
			clauses = append(clauses, fmt.Sprintf("((metadata->>%s)::timestamptz %s %s::timestamptz)", keyPH, sqlOp, valPH))
		}
	}
	return strings.Join(clauses, " AND "), args, nil
}

// DefaultMetadataCatalog defines the standard allowlisted JSONB metadata fields
// used by Knowledge v2 automatic query filtering (DF-08).
var DefaultMetadataCatalog = map[string]MetadataFieldType{
	"repo":       FieldTypeString,
	"owner":      FieldTypeString,
	"tier":       FieldTypeString,
	"service":    FieldTypeString,
	"priority":   FieldTypeNumber,
	"updated_at": FieldTypeTime,
}

// ExtractQueryFilters parses structured filter tokens (e.g. `repo:aegis`,
// `tier:p1`, `priority>=2`, `updated_at>2026-01-01`) from a search query and
// returns the cleaned natural-language query plus normalized MetadataConditions.
func ExtractQueryFilters(query string, catalog map[string]MetadataFieldType) (cleanQuery string, conds []MetadataCondition) {
	if len(catalog) == 0 {
		return query, nil
	}
	tokens := strings.Fields(query)
	var kept []string
	for _, tok := range tokens {
		matched := false
		for _, sep := range []string{">=", "<=", "!=", ":", "=", ">", "<"} {
			idx := strings.Index(tok, sep)
			if idx <= 0 || idx+len(sep) >= len(tok) {
				continue
			}
			key := strings.ToLower(strings.TrimSpace(tok[:idx]))
			val := strings.TrimSpace(tok[idx+len(sep):])
			ft, ok := catalog[key]
			if !ok {
				continue
			}
			op := sep
			if op == ":" {
				op = "is"
				if ft == FieldTypeNumber {
					op = "="
				} else if ft == FieldTypeTime {
					op = "is"
				}
			}
			norm, err := NormalizeMetadataConditions([]MetadataCondition{{Field: key, Operator: op, Value: val}}, catalog)
			if err == nil && len(norm) == 1 {
				conds = append(conds, norm[0])
				matched = true
				break
			}
		}
		if !matched {
			kept = append(kept, tok)
		}
	}
	cleanQuery = strings.TrimSpace(strings.Join(kept, " "))
	if cleanQuery == "" {
		cleanQuery = query
	}
	return cleanQuery, conds
}
