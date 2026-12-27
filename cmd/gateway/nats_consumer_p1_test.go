package gateway

import (
	"testing"

	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/stream"
)

func TestPublishToHubNonZeroExitCodeFoldsToFailedOrCancelled(t *testing.T) {
	store := cluster.NewRunStateStore()
	hub := stream.NewHub()
	var tapped []RunEvent
	c := &NatsConsumer{
		hub:        hub,
		runStore:   store,
		tap:        func(ev RunEvent) { tapped = append(tapped, ev) },
		tapTrusted: true,
		writeFence: cluster.NewClosedRunWriteFence(),
	}

	// Non-zero exit_code on a legacy "completed" envelope must become FAILED.
	c.publishToHub([]byte(`{"event_id":"ev_1","run_id":"run_fail","seq":1,"type":"completed","exit_code":1}`))
	if st, ok := store.Get("run_fail"); !ok || st != cluster.RunFailed {
		t.Fatalf("run_fail status = (%q, %v), want %q", st, ok, cluster.RunFailed)
	}

	// Exit code 130 (SIGINT/cancelled) on "completed" must become CANCELLED.
	c.publishToHub([]byte(`{"event_id":"ev_2","run_id":"run_sigint","seq":1,"type":"completed","exit_code":130}`))
	if st, ok := store.Get("run_sigint"); !ok || st != cluster.RunCancelled {
		t.Fatalf("run_sigint status = (%q, %v), want %q", st, ok, cluster.RunCancelled)
	}

	// Exit code 0 remains COMPLETED.
	c.publishToHub([]byte(`{"event_id":"ev_3","run_id":"run_ok","seq":1,"type":"completed","exit_code":0}`))
	if st, ok := store.Get("run_ok"); !ok || st != cluster.RunCompleted {
		t.Fatalf("run_ok status = (%q, %v), want %q", st, ok, cluster.RunCompleted)
	}

	if len(tapped) != 3 {
		t.Fatalf("tapped = %d events, want 3", len(tapped))
	}
	if tapped[0].State != "failed" || tapped[1].State != "cancelled" || tapped[2].State != "completed" {
		t.Fatalf("tapped states = [%s, %s, %s], want [failed, cancelled, completed]",
			tapped[0].State, tapped[1].State, tapped[2].State)
	}
}

func TestPublishToHubWithSubjectSkipsRawCancelPayload(t *testing.T) {
	store := cluster.NewRunStateStore()
	hub := stream.NewHub()
	c := &NatsConsumer{
		hub:        hub,
		runStore:   store,
		writeFence: cluster.NewClosedRunWriteFence(),
	}
	// Raw runID string (not JSON) on .run.cancel must be silently ignored.
	c.publishToHubWithSubject("aegis.v1.ws_1.run.cancel", []byte("run_abc123"))
	if len(hub.Retained("run_abc123")) != 0 {
		t.Fatalf("expected 0 retained events, got %d", len(hub.Retained("run_abc123")))
	}
}

func TestIsTrustedNatsBusMTLS(t *testing.T) {
	t.Setenv("AEGIS_NATS_CLIENT_CERT", "")
	t.Setenv("AEGIS_NATS_CLIENT_KEY", "")
	t.Setenv("AEGIS_TLS_CLIENT_CERT", "")
	t.Setenv("AEGIS_TLS_CLIENT_KEY", "")

	if ok, _ := IsTrustedNatsBus("tls://nats.internal:4222"); ok {
		t.Fatal("expected tls:// without user or mTLS client cert to be untrusted")
	}
	if ok, _ := IsTrustedNatsBus("tls://user:pass@nats.internal:4222"); !ok {
		t.Fatal("expected tls:// with credentials to be trusted")
	}

	t.Setenv("AEGIS_NATS_CLIENT_CERT", "/etc/aegis/nats.crt")
	t.Setenv("AEGIS_NATS_CLIENT_KEY", "/etc/aegis/nats.key")
	if ok, reason := IsTrustedNatsBus("tls://nats.internal:4222"); !ok {
		t.Fatalf("expected tls:// with mTLS client cert/key to be trusted, got reason=%q", reason)
	}
	if ok, _ := IsTrustedNatsBus("nats://nats.internal:4222"); ok {
		t.Fatal("expected plaintext nats:// to remain untrusted even with mTLS env vars")
	}
}
