package router

import "testing"

func TestTransferSpacePluginsVaultAndDashboard(t *testing.T) {
	if err := ValidateTransferSpace(TransferManifest{TotalBytes: 1000}, 1100); err == nil {
		t.Fatal("expected headroom error")
	}
	if err := ValidatePluginManifest(PluginManifest{ID: "p", Version: "1", HasPanel: true, Sandbox: "none"}); err == nil {
		t.Fatal("panel plugin must require isolated-iframe")
	}
	if err := CheckVaultSecretRequest(false, "bw://prod/key"); err == nil {
		t.Fatal("vault request must require approval")
	}
	if CanViewDashboardPreview("private", false, false) {
		t.Fatal("private preview must deny anonymous")
	}
	if !CanViewDashboardPreview("private", false, true) {
		t.Fatal("password-matched preview must allow")
	}
}
