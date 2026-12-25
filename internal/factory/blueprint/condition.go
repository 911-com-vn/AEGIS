package blueprint

// Condition is a test on one key of a stage's outputs (x-aegis.if). The outputs
// are written by the agent, so it is only as trustworthy as that agent: it
// routes work, and never opens or closes a gate.
type Condition struct {
	Output string   `json:"output"`
	Equals any      `json:"equals,omitempty"`
	GTE    *float64 `json:"gte,omitempty"`
	LTE    *float64 `json:"lte,omitempty"`
}

func conditionOf(x map[string]any) *Condition {
	m, ok := x["if"].(map[string]any)
	if !ok {
		return nil
	}
	c := &Condition{Equals: m["equals"]}
	c.Output, _ = m["output"].(string)
	if n, ok := number(m["gte"]); ok {
		c.GTE = &n
	}
	if n, ok := number(m["lte"]); ok {
		c.LTE = &n
	}
	return c
}

// Eval reports whether the outputs satisfy the condition. decided is false when
// the output is missing or has another type, so the data cannot answer.
func (c Condition) Eval(outputs map[string]any) (holds, decided bool) {
	got, ok := outputs[c.Output]
	if !ok {
		return false, false
	}
	switch want := c.Equals.(type) {
	case string:
		s, ok := got.(string)
		return ok && s == want, ok
	case bool:
		v, ok := got.(bool)
		return ok && v == want, ok
	}
	n, ok := number(got)
	if !ok {
		return false, false
	}
	if want, ok := number(c.Equals); ok {
		return n == want, true
	}
	if c.GTE != nil {
		return n >= *c.GTE, true
	}
	if c.LTE != nil {
		return n <= *c.LTE, true
	}
	return false, false
}

// RouteByData applies the edge conditions in declaration order. chosen is the
// first edge that holds with no undecided condition before it. Otherwise open
// lists the edges the data did not rule out, for the foreman to choose among.
func RouteByData(edges []Edge, outputs map[string]any) (chosen *Edge, open []Edge) {
	undecided := false
	for i, e := range edges {
		if e.If == nil {
			open = append(open, e)
			continue
		}
		holds, decided := e.If.Eval(outputs)
		switch {
		case !decided:
			undecided = true
			open = append(open, e)
		case holds && !undecided:
			return &edges[i], nil
		case holds:
			open = append(open, e)
		}
	}
	return nil, open
}

func number(v any) (float64, bool) {
	switch n := v.(type) {
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case uint64:
		return float64(n), true
	case float64:
		return n, true
	}
	return 0, false
}
