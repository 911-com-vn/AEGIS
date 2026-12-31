package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFactorySubmitDirectTokenAndBodyFile(t *testing.T) {
	var gotAuth, gotPath string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotPath = r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"wi_TEST99","state":"queued","current_stage":"security_scan","title":"Audit"}`))
	}))
	defer srv.Close()

	bodyPath := filepath.Join(t.TempDir(), "order.md")
	if err := os.WriteFile(bodyPath, []byte("# Order\nCheck authz"), 0o600); err != nil {
		t.Fatal(err)
	}

	var out, errBuf bytes.Buffer
	rc := factoryMain([]string{
		"submit",
		"--gateway", srv.URL,
		"--factory", "fac_123",
		"--title", "Audit",
		"--body-file", bodyPath,
		"--stage", "security_scan",
		"--budget", "2.5",
		"--token", "tok_test_abc",
	}, &out, &errBuf)
	if rc != 0 {
		t.Fatalf("rc=%d stderr=%s", rc, errBuf.String())
	}
	if gotPath != "/api/v1/factories/fac_123/work-items" {
		t.Fatalf("path=%q", gotPath)
	}
	if gotAuth != "Bearer tok_test_abc" {
		t.Fatalf("auth=%q", gotAuth)
	}
	if gotBody["start_stage"] != "security_scan" || gotBody["body"] != "# Order\nCheck authz" {
		t.Fatalf("unexpected payload: %+v", gotBody)
	}
	if !strings.Contains(out.String(), "wi_TEST99") {
		t.Fatalf("stdout=%q", out.String())
	}
}

func TestFactorySubmitOIDCClientCredentials(t *testing.T) {
	oidcSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}
		if r.Form.Get("grant_type") != "client_credentials" || r.Form.Get("client_id") != "aegis-cli" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"access_token":"oidc_tok_xyz"}`))
	}))
	defer oidcSrv.Close()

	gwSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer oidc_tok_xyz" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"wi_OIDC1","state":"queued"}`))
	}))
	defer gwSrv.Close()

	t.Setenv("AEGIS_API_TOKEN", "")
	t.Setenv("AEGIS_OIDC_TOKEN_URL", oidcSrv.URL)
	t.Setenv("AEGIS_CLI_CLIENT_ID", "aegis-cli")
	t.Setenv("AEGIS_CLI_CLIENT_SECRET", "super-secret")

	var out, errBuf bytes.Buffer
	rc := factoryMain([]string{
		"submit",
		"--gateway", gwSrv.URL,
		"--factory", "fac_abc",
		"--title", "OIDC test",
		"--json",
	}, &out, &errBuf)
	if rc != 0 {
		t.Fatalf("rc=%d stderr=%s", rc, errBuf.String())
	}
	if !strings.Contains(out.String(), `"wi_OIDC1"`) {
		t.Fatalf("stdout=%q", out.String())
	}
}

func TestFactorySubmitValidationErrors(t *testing.T) {
	t.Setenv("AEGIS_FACTORY_ID", "")
	var out, errBuf bytes.Buffer
	if rc := factoryMain([]string{"submit", "--title", "Missing factory"}, &out, &errBuf); rc != 2 {
		t.Fatalf("expected rc=2 for missing factory, got %d", rc)
	}
	errBuf.Reset()
	if rc := factoryMain([]string{"submit", "--factory", "fac_1"}, &out, &errBuf); rc != 2 {
		t.Fatalf("expected rc=2 for missing title, got %d", rc)
	}
}
