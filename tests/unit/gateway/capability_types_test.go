package gateway

import (
    "encoding/json"
    "testing"
    "time"

    "github.com/aegis/aegis/internal/capability"
)

func TestScopeMarshalUnmarshal(t *testing.T) {
    s := capability.Scope{"git.push", "db.read"}
    data, err := json.Marshal(s)
    if err != nil {
        t.Fatalf("marshal: %v", err)
    }
    var got capability.Scope
    if err := json.Unmarshal(data, &got); err != nil {
        t.Fatalf("unmarshal: %v", err)
    }
    if len(got) != 2 || got[0] != "git.push" || got[1] != "db.read" {
        t.Errorf("round-trip mismatch: %v", got)
    }
}

func TestClaimsValidate(t *testing.T) {
    now := time.Now()
    valid := capability.Claims{
        Subject:   "agt_test",
        Workspace: "ws_test",
        Scope:     capability.Scope{"git.push"},
        RiskClass: "write.shared",
        Depth:     0,
        MaxDepth:  3,
        IssuedAt:  now,
        ExpiresAt: now.Add(1 * time.Hour),
        AuthorityChain: []string{"usr_root"},
    }
    if err := valid.Validate(); err != nil {
        t.Errorf("valid claims: unexpected error: %v", err)
    }
}

func TestClaimsValidateErrors(t *testing.T) {
    bad := capability.Claims{
        Subject:   "badprefix",
        Workspace: "ws_test",
        Scope:     capability.Scope{"x"},
        RiskClass: "read",
        Depth:     0,
        MaxDepth:  3,
        IssuedAt:  time.Now(),
        ExpiresAt: time.Now().Add(time.Hour),
    }
    if err := bad.Validate(); err == nil {
        t.Error("expected error for invalid subject prefix")
    }
}

func TestRiskClassValid(t *testing.T) {
    for _, rc := range []capability.RiskClass{capability.RiskRead, capability.RiskWriteLocal, capability.RiskWriteShared, capability.RiskDestructive} {
        if !rc.Valid() {
            t.Errorf("risk class %q should be valid", rc)
        }
    }
    bad := capability.RiskClass("nonsense")
    if bad.Valid() {
        t.Error("nonsense risk class should be invalid")
    }
}
