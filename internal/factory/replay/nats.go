package replay

import (
	"context"
	"fmt"
	"strings"

	"github.com/nats-io/nats.go"
)

// Reader reads the events of a run from the JetStream stream that keeps them. An
// event was scrubbed of secrets by the node that sent it.
type Reader struct{ Conn *nats.Conn }

// Events returns what was recorded of a run, oldest first. With an error it
// returns what it had read by then.
func (r Reader) Events(ctx context.Context, workspaceID, runID string) ([][]byte, error) {
	for _, token := range []string{workspaceID, runID} {
		if token == "" || strings.ContainsAny(token, "*>. \t\r\n") {
			return nil, fmt.Errorf("replay: %q cannot be part of a subject", token)
		}
	}
	js, err := r.Conn.JetStream(nats.Context(ctx))
	if err != nil {
		return nil, err
	}
	subject := fmt.Sprintf("aegis.v1.%s.run.*.%s.>", workspaceID, runID)
	sub, err := js.SubscribeSync(subject, nats.OrderedConsumer())
	if err != nil {
		return nil, err
	}
	defer func() { _ = sub.Unsubscribe() }()
	info, err := sub.ConsumerInfo()
	if err != nil {
		return nil, err
	}
	if info.NumPending == 0 && info.Delivered.Consumer == 0 {
		return nil, nil
	}
	var out [][]byte
	for {
		msg, err := sub.NextMsgWithContext(ctx)
		if err != nil {
			return out, err
		}
		// A dispatch is on the same subjects, and it holds the credentials of the run.
		if !strings.HasSuffix(msg.Subject, ".dispatch") {
			out = append(out, msg.Data)
		}
		if meta, err := msg.Metadata(); err != nil || meta.NumPending == 0 {
			return out, err
		}
	}
}
