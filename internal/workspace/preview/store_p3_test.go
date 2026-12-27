package preview

import (
	"testing"
)

func TestPostgresStoreGetUpstreamResolvesEmptyWorkspaceUniquely(t *testing.T) {
	s := NewPostgresStore(nil)
	if err := s.RegisterUpstream(t.Context(), Upstream{
		ID:          "tun_1",
		WorkspaceID: "ws_alpha",
		BaseURL:     "http://127.0.0.1:9001",
	}); err != nil {
		t.Fatalf("RegisterUpstream: %v", err)
	}

	got, err := s.GetUpstream(t.Context(), "", "tun_1")
	if err != nil {
		t.Fatalf("GetUpstream('', 'tun_1') err = %v", err)
	}
	if got.WorkspaceID != "ws_alpha" || got.BaseURL != "http://127.0.0.1:9001" {
		t.Fatalf("unexpected upstream: %+v", got)
	}

	if _, err := s.GetUpstream(t.Context(), "", "tun_missing"); err != ErrUpstreamNotRegistered {
		t.Fatalf("missing tunnel err = %v, want ErrUpstreamNotRegistered", err)
	}
}
