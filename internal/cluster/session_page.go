package cluster

// F17-Δ10 #75: Paginated run/session scanner helper.

type RunPage struct {
	Items  []RunRecord `json:"items"`
	Total  int         `json:"total"`
	Offset int         `json:"offset"`
	Limit  int         `json:"limit"`
}

func PageRunRecords(all []RunRecord, offset, limit int) RunPage {
	if offset < 0 {
		offset = 0
	}
	if limit <= 0 {
		limit = 50
	}
	if offset >= len(all) {
		return RunPage{Items: nil, Total: len(all), Offset: offset, Limit: limit}
	}
	end := offset + limit
	if end > len(all) {
		end = len(all)
	}
	return RunPage{Items: all[offset:end], Total: len(all), Offset: offset, Limit: limit}
}
