package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestHTTPEmbedder(t *testing.T) {
	dims := 3
	var got struct{ Model, Input string }
	var authz, path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		authz, path = r.Header.Get("Authorization"), r.URL.Path
		vec := make([]float32, dims)
		vec[0] = 1
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"embedding": vec}}})
	}))
	defer srv.Close()

	e, err := NewHTTPEmbedder(srv.URL+"/v1/", "m1", "k")
	if err != nil {
		t.Fatal(err)
	}
	vec, err := e.Embed(t.Context(), "ask ada@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if len(vec) != embedDim || vec[0] != 1 {
		t.Errorf("vector has %d dimensions, first %v", len(vec), vec[0])
	}
	if path != "/v1/embeddings" || authz != "Bearer k" || got.Model != "m1" {
		t.Errorf("request: %s %q %+v", path, authz, got)
	}
	if strings.Contains(got.Input, "ada@example.com") {
		t.Errorf("PII left the gateway: %q", got.Input)
	}

	dims = embedDim + 1
	if _, err := e.Embed(t.Context(), "x"); err == nil {
		t.Error("a vector too large for the column was accepted")
	}
	srv.Close()
	if _, err := e.Embed(t.Context(), "x"); err == nil {
		t.Error("an unreachable endpoint gave no error")
	}
}

// A 3xx must never be followed: the default client replays Authorization:
// Bearer and the request body to the redirect target, which lets a
// misconfigured or hostile endpoint harvest the embedder's API key.
func TestHTTPEmbedderRefusesRedirects(t *testing.T) {
	codes := []int{
		http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther,
		http.StatusTemporaryRedirect, http.StatusPermanentRedirect,
	}
	for _, code := range codes {
		t.Run(http.StatusText(code), func(t *testing.T) {
			var hits int
			var authz, body string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/embeddings" {
					http.Redirect(w, r, "/v2/embeddings", code)
					return
				}
				hits++
				authz = r.Header.Get("Authorization")
				raw, _ := io.ReadAll(r.Body)
				body = string(raw)
				_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"embedding": []float32{1}}}})
			}))
			defer srv.Close()

			e, err := NewHTTPEmbedder(srv.URL+"/v1", "m1", "secret-key")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := e.Embed(t.Context(), "hello"); err == nil {
				t.Error("a redirect was followed instead of refused")
			}
			if hits != 0 || authz != "" || body != "" {
				t.Errorf("redirect target received the request: hits=%d authz=%q body=%q", hits, authz, body)
			}
		})
	}
}

// Transport failures must not surface raw *url.Error values, which quote the
// endpoint URL (and anything secret in it) to callers and logs.
func TestHTTPEmbedderErrorIsRedacted(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	base := srv.URL + "/v1"
	srv.Close()

	e, err := NewHTTPEmbedder(base, "m1", "secret-key")
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.Embed(t.Context(), "x")
	if err == nil {
		t.Fatal("an unreachable endpoint gave no error")
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		t.Errorf("raw *url.Error returned: %v", err)
	}
	for _, leak := range []string{srv.URL, "/v1/embeddings", "secret-key"} {
		if strings.Contains(err.Error(), leak) {
			t.Errorf("error leaks %q: %v", leak, err)
		}
	}
}

func TestNewHTTPEmbedderNeedsConfig(t *testing.T) {
	for _, c := range [][2]string{{"", "m"}, {"file:///x", "m"}, {"https://h/v1", ""}} {
		if _, err := NewHTTPEmbedder(c[0], c[1], ""); err == nil {
			t.Errorf("accepted %v", c)
		}
	}
}

type fixedProvider struct {
	Noop
	snips []Snippet
}

func (p fixedProvider) Retrieve(context.Context, RetrieveQuery) ([]Snippet, error) {
	return p.snips, nil
}

func TestRetrieveRedactsStoredRecords(t *testing.T) {
	stored := []Snippet{{Text: "mail ada@example.com about indexes", Source: "postgres://u:pw@db/x", Vault: "wiki"}}
	got, err := NewGuarded(fixedProvider{snips: stored}, nil).Retrieve(t.Context(), RetrieveQuery{Query: "q", Deadline: time.Second})
	if err != nil || len(got) != 1 {
		t.Fatalf("got %v, %v", got, err)
	}
	if strings.Contains(got[0].Text, "ada@") || strings.Contains(got[0].Source, "pw") || !strings.Contains(got[0].Text, "about indexes") {
		t.Errorf("snippet %+v", got[0])
	}
	if !strings.Contains(stored[0].Text, "ada@") {
		t.Error("the provider's own slice was modified")
	}
}
