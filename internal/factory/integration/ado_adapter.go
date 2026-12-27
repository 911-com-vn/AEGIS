package integration

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// ADOAdapter handles Azure DevOps service hooks and work-item comments (D19.9 DLP).
type ADOAdapter struct {
	outbound *OutboundHTTP
	baseURL  string
}

func (a *ADOAdapter) Source() string { return "azure_devops" }

func (a *ADOAdapter) Verify(headers http.Header, rawBody []byte, secret []byte) bool {
	if len(secret) == 0 {
		return false
	}
	sig := strings.TrimPrefix(strings.TrimSpace(headers.Get("X-ADO-Signature")), "sha256=")
	if sig == "" {
		return false
	}
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write(rawBody)
	want := hex.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(strings.ToLower(sig)), []byte(want))
}

func (a *ADOAdapter) Normalize(rawBody []byte) (Event, error) {
	var obj map[string]any
	if err := json.Unmarshal(rawBody, &obj); err != nil {
		return Event{}, fmt.Errorf("%w: invalid json", ErrUnsupportedEvent)
	}
	res := jsonMap(obj["resource"])
	ev := Event{
		Source:     "azure_devops",
		Provider:   "azure_devops",
		EventKind:  "azure_devops." + firstNonEmpty(jsonString(obj, "eventType"), "event"),
		DeliveryID: jsonString(obj, "id"),
		Data:       append(json.RawMessage(nil), rawBody...),
		Thread: &ReplyTarget{
			Source:  "azure_devops",
			Kind:    "issue",
			IssueID: jsonString(res, "id"),
			Repo:    jsonString(jsonMap(res["repository"]), "name"),
		},
	}
	return ev, nil
}

func (a *ADOAdapter) Reply(ctx context.Context, t ReplyTarget, m OutboundMessage) (string, error) {
	tok := resolveOutboundToken(ctx, a.outbound, t.WorkspaceID, "azure_devops", t.Repo, "AEGIS_ADO_TOKEN")
	if tok == "" {
		return "", ErrOutboundUnconfigured
	}
	base := strings.TrimRight(a.baseURL, "/")
	if base == "" {
		return "", ErrOutboundUnconfigured
	}
	endpoint := fmt.Sprintf("%s/_apis/wit/workItems/%s/comments?api-version=7.1-preview.4", base, t.IssueID)
	resp, err := a.outbound.Do(ctx, http.MethodPost, endpoint, tok, map[string]any{"text": m.Body}, m.Headers[HeaderWorkItem], m.Headers[HeaderAuthorityChainHash], nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("azure_devops reply http %d", resp.StatusCode)
	}
	return "ado:" + t.IssueID, nil
}
