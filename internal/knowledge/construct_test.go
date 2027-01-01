package knowledge

import "testing"

func TestResolveEmbedConfigFromEnv_ExplicitAndGeminiAutoFallback(t *testing.T) {
	// 1. Explicit AEGIS_EMBED_* always wins
	t.Setenv("AEGIS_EMBED_URL", "https://custom.local/v1")
	t.Setenv("AEGIS_EMBED_MODEL", "text-embedding-3-small")
	t.Setenv("AEGIS_EMBED_API_KEY", "sk-explicit")
	t.Setenv("AEGIS_GEMINI_API_KEY", "gm-fallback")
	u, m, k := resolveEmbedConfigFromEnv()
	if u != "https://custom.local/v1" || m != "text-embedding-3-small" || k != "sk-explicit" {
		t.Fatalf("explicit config mismatch: got (%q,%q,%q)", u, m, k)
	}

	// 2. Auto-fallback to Gemini when AEGIS_EMBED_URL is unset
	t.Setenv("AEGIS_EMBED_URL", "")
	t.Setenv("AEGIS_EMBED_MODEL", "")
	t.Setenv("AEGIS_EMBED_API_KEY", "")
	t.Setenv("AEGIS_EMBED_AUTO_GEMINI", "")
	u, m, k = resolveEmbedConfigFromEnv()
	if u != defaultGeminiEmbedURL || m != defaultGeminiEmbedModel || k != "gm-fallback" {
		t.Fatalf("gemini fallback mismatch: got (%q,%q,%q)", u, m, k)
	}

	// 3. Opt-out via AEGIS_EMBED_AUTO_GEMINI=0
	t.Setenv("AEGIS_EMBED_AUTO_GEMINI", "0")
	u, m, k = resolveEmbedConfigFromEnv()
	if u != "" || m != "" || k != "" {
		t.Fatalf("expected disabled when AEGIS_EMBED_AUTO_GEMINI=0, got (%q,%q,%q)", u, m, k)
	}
}
