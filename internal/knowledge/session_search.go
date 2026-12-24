package knowledge

import "strings"

// F17-Δ10 #74: Bounded keyword session search with pagination.

type SessionDoc struct {
	SessionID string `json:"session_id"`
	Title     string `json:"title"`
	Body      string `json:"body"`
}

func SearchSessionDocs(docs []SessionDoc, query string, offset, limit int) []SessionDoc {
	q := strings.ToLower(strings.TrimSpace(query))
	if limit <= 0 {
		limit = 20
	}
	var hits []SessionDoc
	for _, d := range docs {
		if q == "" || strings.Contains(strings.ToLower(d.Title+" "+d.Body), q) {
			hits = append(hits, d)
		}
	}
	if offset >= len(hits) {
		return nil
	}
	end := offset + limit
	if end > len(hits) {
		end = len(hits)
	}
	return hits[offset:end]
}
