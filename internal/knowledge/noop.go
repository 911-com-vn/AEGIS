package knowledge

import "context"

type Noop struct{}

func (Noop) Retrieve(context.Context, RetrieveQuery) ([]Snippet, error) { return nil, nil }
func (Noop) Ingest(context.Context, Record) error                       { return nil }
func (Noop) Health(context.Context) Health {
	return Health{OK: true, LatencyP95Ms: 0}
}
