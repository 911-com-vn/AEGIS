package approval

import (
    "os"
    "path/filepath"
    "testing"
)

func TestLoadRoutingConfig(t *testing.T) {
    dir := t.TempDir()
    path := filepath.Join(dir, "routing.yaml")
    content := []byte(`routes:
  - workspace_id: ws_a
    approvers: [usr_alice, usr_bob]
    on_call: usr_ono
  - workspace_id: ws_b
    approvers: [usr_default]
    on_call: usr_ono
`)
    if err := os.WriteFile(path, content, 0644); err != nil {
        t.Fatal(err)
    }
    cfg, err := LoadRoutingConfig(path)
    if err != nil {
        t.Fatalf("LoadRoutingConfig: %v", err)
    }
    if len(cfg.Routes) != 2 {
        t.Fatalf("Routes: got %d want 2", len(cfg.Routes))
    }
    rs := cfg.Lookup("ws_a")
    if rs == nil {
        t.Fatal("Lookup ws_a: nil")
    }
    if len(rs.Approvers) != 2 || rs.Approvers[0] != "usr_alice" {
        t.Errorf("Approvers: %v", rs.Approvers)
    }
    if rs.OnCall != "usr_ono" {
        t.Errorf("OnCall: got %q", rs.OnCall)
    }
}

func TestLoadRoutingConfigMissing(t *testing.T) {
    if _, err := LoadRoutingConfig("/no/such/path.yaml"); err == nil {
        t.Error("expected error for missing file")
    }
}

func TestRoutingWebhookURLs(t *testing.T) {
    dir := t.TempDir()
    path := filepath.Join(dir, "routing.yaml")
    content := []byte(`routes:
  - workspace_id: ws_a
    approvers: [usr_a]
    on_call: usr_ono
    webhook_url: https://example.com/hook
    signing_key: secret123
`)
    if err := os.WriteFile(path, content, 0644); err != nil {
        t.Fatal(err)
    }
    cfg, err := LoadRoutingConfig(path)
    if err != nil {
        t.Fatal(err)
    }
    rs := cfg.Lookup("ws_a")
    if rs == nil {
        t.Fatal("nil")
    }
    if rs.WebhookURL != "https://example.com/hook" {
        t.Errorf("WebhookURL: got %q", rs.WebhookURL)
    }
    urls := cfg.WebhookURLs()
    if urls["ws_a"] != "https://example.com/hook" {
        t.Errorf("WebhookURLs: %v", urls)
    }
    keys := cfg.SigningKeys()
    if string(keys["ws_a"]) != "secret123" {
        t.Errorf("SigningKeys: %v", keys)
    }
}
