package gateway

import (
	"bytes"
	"log"
	"strings"
	"testing"
)

func TestPublishToHubWithSubject_SkipsDispatchAndCancelWithoutMisfitLog(t *testing.T) {
	var buf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(origOut)

	c := &NatsConsumer{}
	// DispatchTask payload intentionally has no "type" field and carries run credentials.
	dispatchPayload := []byte(`{"run_id":"run_1","workspace_id":"ws_default","prompt":"hello","engine":"claude"}`)
	c.publishToHubWithSubject("aegis.v1.ws_default.run.node_claude_01.run_1.dispatch", dispatchPayload)
	c.publishToHubWithSubject("aegis.v1.ws_default.run.cancel", []byte("run_1"))

	if got := buf.String(); strings.Contains(got, "frame misfit") {
		t.Fatalf("expected dispatch/cancel subjects to skip frame misfit logging, got: %s", got)
	}
}
