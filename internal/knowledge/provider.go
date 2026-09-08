package knowledge

import (
	"context"
	"time"
)

type RetrieveQuery struct {
	WorkspaceID  string
	Query        string
	FilesInScope []string
	Vaults       []string
	BudgetTokens int
	Deadline     time.Duration
}

type Snippet struct {
	Text       string
	Vault      string
	Source     string
	Confidence float64
	Tokens     int
}

type Record struct {
	WorkspaceID string
	Vault       string
	Body        string
	Source      string
	Confidence  float64
}

type Health struct {
	OK           bool
	LatencyP95Ms int
}

type Provider interface {
	Retrieve(ctx context.Context, q RetrieveQuery) ([]Snippet, error)
	Ingest(ctx context.Context, rec Record) error
	Health(ctx context.Context) Health
}
