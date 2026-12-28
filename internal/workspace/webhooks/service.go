package webhooks

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/automation"
	"github.com/aegis/aegis/internal/factory/integration"
	"github.com/aegis/aegis/internal/redact"
	"github.com/aegis/aegis/internal/workspace"
)

// Service registers outbound webhooks and delivers signed, redacted payloads.
type Service struct {
	Store       Store
	Guard       *Guard
	Secrets     SecretLookup
	Doer        HTTPDoer
	MaxAttempts int
	BaseBackoff time.Duration
	Sleep       func(ctx context.Context, d time.Duration) error
	Now         func() time.Time
}

func (s *Service) guard() *Guard {
	if s.Guard != nil {
		return s.Guard
	}
	return &Guard{}
}

func (s *Service) doer() HTTPDoer {
	if s.Doer != nil {
		return s.Doer
	}
	return &http.Client{
		Transport: s.guard().SafeTransport(),
		Timeout:   10 * time.Second,
		// Never follow redirects on outbound signed webhook deliveries (prevents
		// HTTPS->HTTP downgrade and leaking signatures to redirected targets).
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func (s *Service) sleep(ctx context.Context, d time.Duration) error {
	if s.Sleep != nil {
		return s.Sleep(ctx, d)
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

func (s *Service) clock() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

type RegisterInput struct {
	WorkspaceID   string
	TargetURL     string
	EventTypes    []string
	SecretRef     string
	CreatedBy     string
	WorkflowEdges map[string][]string
}

// Register validates the target against SSRF and stores only secret_ref.
func (s *Service) Register(ctx context.Context, p auth.Principal, in RegisterInput) (WebhookDTO, error) {
	if in.WorkspaceID == "" || !p.HasWorkspaceAccess(in.WorkspaceID) || in.CreatedBy == "" {
		return WebhookDTO{}, ErrForbidden
	}
	if len(in.EventTypes) == 0 {
		return WebhookDTO{}, ErrInvalidInput
	}
	if len(in.WorkflowEdges) > 0 {
		if err := ValidateWorkflowGraph(in.WorkflowEdges); err != nil {
			return WebhookDTO{}, ErrInvalidInput
		}
	}
	if !strings.HasPrefix(in.SecretRef, "vault:") && !strings.HasPrefix(in.SecretRef, "env:") && !strings.HasPrefix(in.SecretRef, "kms:") {
		return WebhookDTO{}, ErrInvalidInput
	}
	if err := s.guard().ValidateTarget(ctx, in.TargetURL); err != nil {
		return WebhookDTO{}, err
	}
	id, err := workspace.NewID("owh_")
	if err != nil {
		return WebhookDTO{}, err
	}
	w := Webhook{
		ID: id, WorkspaceID: in.WorkspaceID, TargetURL: in.TargetURL,
		EventTypes: append([]string(nil), in.EventTypes...),
		SecretRef: in.SecretRef, Enabled: true,
		CreatedBy: in.CreatedBy, CreatedAt: s.clock(),
	}
	if err := s.Store.Create(ctx, w); err != nil {
		return WebhookDTO{}, err
	}
	return w.DTO(), nil
}

// ValidateWorkflowGraph checks a workflow adjacency map for cycles (#294).
func ValidateWorkflowGraph(edges map[string][]string) error {
	if automation.HasWorkflowCycle(edges) {
		return errors.New("workflow graph contains a cycle")
	}
	return nil
}

// Sign computes the X-AEGIS-Signature: v1=<hex> header over the raw body using
// the shared F19 AegisV1 HMAC-SHA256 scheme.
func Sign(secret, body []byte) string {
	v, err := integration.NewVerifier(integration.SchemeAegisV1, secret)
	if err != nil {
		return ""
	}
	return v.Sign(body)
}

func redactedPayload(ev Event) []byte {
	raw, err := json.Marshal(ev.Payload)
	if err != nil {
		raw = []byte("{}")
	}
	clean, _ := redact.Redact(string(raw))
	if !json.Valid([]byte(clean)) {
		out, _ := json.Marshal(map[string]string{"redacted": clean})
		return out
	}
	return []byte(clean)
}

func (s *Service) Deliver(ctx context.Context, ev Event) []DeliveryResult {
	rows, err := s.Store.List(ctx, ev.WorkspaceID)
	if err != nil {
		return nil
	}
	results := []DeliveryResult{}
	body := redactedPayload(ev)
	attemptsMax := s.MaxAttempts
	if attemptsMax <= 0 {
		attemptsMax = MaxAttempts
	}
	base := s.BaseBackoff
	if base <= 0 {
		base = 200 * time.Millisecond
	}
	for _, w := range rows {
		if !w.Enabled || !subscribes(w.EventTypes, ev.Type) {
			continue
		}
		res := DeliveryResult{WebhookID: w.ID, EventType: ev.Type, Backoffs: []time.Duration{}}
		// SSRF guard at delivery time (DNS could have changed since registration).
		if err := s.guard().ValidateTarget(ctx, w.TargetURL); err != nil {
			res.LastError = err.Error()
			results = append(results, res)
			continue
		}
		if s.Secrets == nil {
			res.LastError = ErrSecretMissing.Error()
			results = append(results, res)
			continue
		}
		secret, err := s.Secrets.Lookup(ctx, w.SecretRef)
		if err != nil || len(secret) == 0 {
			res.LastError = ErrSecretMissing.Error()
			results = append(results, res)
			continue
		}
		sig := Sign(secret, body)
		deliveryID := ev.DeliveryID
		if deliveryID == "" {
			deliveryID = "dlv_" + w.ID + "_" + ev.Type
		}
		for attempt := 1; attempt <= attemptsMax; attempt++ {
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.TargetURL, bytes.NewReader(body))
			if err != nil {
				res.LastError = err.Error()
				break
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set(SignatureHeader, sig)
			req.Header.Set(DeliveryHeader, deliveryID)
			req.Header.Set(EventHeader, ev.Type)
			resp, err := s.doer().Do(req)
			if err == nil {
				status := resp.StatusCode
				_ = resp.Body.Close()
				res.Attempts = attempt
				res.StatusCode = status
				if status >= 200 && status < 300 {
					res.OK = true
					break
				}
				res.LastError = "http_status_" + itoa(status)
			} else {
				res.Attempts = attempt
				res.LastError = err.Error()
			}
			if attempt < attemptsMax {
				backoff := base << (attempt - 1)
				res.Backoffs = append(res.Backoffs, backoff)
				if serr := s.sleep(ctx, backoff); serr != nil {
					break
				}
			}
		}
		results = append(results, res)
	}
	return results
}

func subscribes(list []string, eventType string) bool {
	for _, e := range list {
		if e == eventType || e == "*" {
			return true
		}
	}
	return false
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	out := ""
	for n > 0 {
		out = string(rune('0'+n%10)) + out
		n /= 10
	}
	return out
}
