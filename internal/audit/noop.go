package audit

import "context"

// NoopLedger is an in-process audit.Ledger that drops every event. Useful
// for unit tests and for running the Gateway without a backing database
// (F3 dev mode; production wires PostgresLedger).
type NoopLedger struct{}

func (NoopLedger) Append(_ context.Context, _ Event) (int64, error) { return 0, nil }
func (NoopLedger) Replay(_ context.Context, _ int64, _ int) ([]Event, error) {
	return nil, nil
}
func (NoopLedger) ReplayChain(_ context.Context, _ int64, _ int) ([]ChainRow, error) {
	return nil, nil
}
func (NoopLedger) Close() error { return nil }
