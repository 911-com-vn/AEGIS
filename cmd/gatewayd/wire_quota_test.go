package main

import (
	"testing"

	gateway "github.com/aegis/aegis/cmd/gateway"
	"github.com/aegis/aegis/internal/factory/workitem"
)

func TestOnlyTheProviderCanSayThatAnEngineIsOut(t *testing.T) {
	const quota = `"diagnostic":{"category":"quota","source":"provider","resets_at":"2026-12-29T12:00:00Z"}`
	for _, tc := range []struct{ name, state, data, code string }{
		{"provider", "failed", `{"engine":"claude",` + quota + `}`, workitem.ErrProviderQuota},
		{"any other error text", "failed", `{"engine":"claude","diagnostic":{"category":"quota"}}`, "run_failed"},
		{"rate limit", "failed", `{"engine":"claude","diagnostic":{"category":"rate_limit","source":"provider"}}`, "run_failed"},
		{"unknown engine", "failed", `{"engine":"x",` + quota + `}`, "run_failed"},
		{"completed", "completed", `{"engine":"claude",` + quota + `}`, "run_failed"},
	} {
		if _, code := stageResult(gateway.RunEvent{State: tc.state, ErrCode: "run_failed", Data: []byte(tc.data)}); code != tc.code {
			t.Errorf("%s: code = %q, want %q", tc.name, code, tc.code)
		}
	}
}
