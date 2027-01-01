package knowledge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/redact"
)

// HTTPEmbedder calls an OpenAI-compatible /embeddings endpoint, which hosted
// providers and local servers (Ollama, vLLM, TEI) all offer.
type HTTPEmbedder struct {
	url, model, apiKey string
	client             *http.Client
}

// NewHTTPEmbedder builds an embedder. baseURL is the API root, for example
// https://host/v1; apiKey may be empty for a local server.
func NewHTTPEmbedder(baseURL, model, apiKey string) (*HTTPEmbedder, error) {
	if !strings.HasPrefix(baseURL, "http://") && !strings.HasPrefix(baseURL, "https://") {
		return nil, errors.New("embedder: URL must be http(s)")
	}
	if model == "" {
		return nil, errors.New("embedder: model is required")
	}
	return &HTTPEmbedder{
		url: strings.TrimRight(baseURL, "/") + "/embeddings", model: model, apiKey: apiKey,
		client: &http.Client{
			Timeout:   10 * time.Second,
			Transport: redact.SafeTransport(nil),
			// Never follow a 3xx: the default policy replays Authorization:
			// Bearer and, for 307/308, the request body to the redirect target.
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}, nil
}

// Embed sends text, redacted, and returns its vector. Models with fewer
// dimensions than the column are padded with zeros, which leaves cosine
// distances unchanged.
func (e *HTTPEmbedder) Embed(ctx context.Context, text string) ([]float32, error) {
	clean, _ := redact.Redact(text)
	payload := map[string]any{"model": e.model, "input": clean, "encoding_format": "float"}
	if strings.Contains(e.url, "generativelanguage.googleapis.com") || strings.HasPrefix(e.model, "gemini-embedding") {
		payload["dimensions"] = embedDim
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if e.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+e.apiKey)
	}
	resp, err := redact.DoSensitiveHTTP(e.client, req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("embedder: status %d", resp.StatusCode)
	}
	var out struct {
		Data []struct {
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&out); err != nil {
		return nil, fmt.Errorf("embedder: decode: %w", err)
	}
	if len(out.Data) != 1 || len(out.Data[0].Embedding) == 0 {
		return nil, errors.New("embedder: no vector in response")
	}
	vec := out.Data[0].Embedding
	if len(vec) > embedDim {
		return nil, fmt.Errorf("embedder: %s returns %d dimensions; at most %d fit", e.model, len(vec), embedDim)
	}
	return append(vec, make([]float32, embedDim-len(vec))...), nil
}
