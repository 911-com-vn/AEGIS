package knowledge

import (
	"context"
	"testing"
)

func TestNewFromEnvNoDSNIsGuardedNoop(t *testing.T) {
	t.Setenv("AEGIS_PG_DSN", "")
	p := NewFromEnv()
	got, err := p.Retrieve(context.Background(), RetrieveQuery{Query: "x"})
	if err != nil || len(got) != 0 {
		t.Fatalf("got=%v err=%v", got, err)
	}
	t.Setenv("AEGIS_KNOWLEDGE", "off")
	got, err = p.Retrieve(context.Background(), RetrieveQuery{Query: "x"})
	if err != nil || len(got) != 0 {
		t.Fatalf("off: got=%v err=%v", got, err)
	}
}

func TestNewFromEnvBadDSNFallsBack(t *testing.T) {
	t.Setenv("AEGIS_PG_DSN", "not-a-dsn")
	p := NewFromEnv()
	if p == nil {
		t.Fatal("nil provider")
	}
	got, err := p.Retrieve(context.Background(), RetrieveQuery{Query: "x"})
	if err != nil || len(got) != 0 {
		t.Fatalf("got=%v err=%v", got, err)
	}
}
