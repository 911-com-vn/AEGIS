package router

import (
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/gofiber/fiber/v3"
)

type WorkItemPrivacyState struct {
	WorkItemID string                    `json:"work_item_id"`
	Visibility string                    `json:"visibility"`
	TrustTier  string                    `json:"trust_tier"`
	Members    []workitem.WorkItemMember `json:"members"`
}

type PrivacyIdentityStore struct {
	mu    sync.RWMutex
	items map[string]WorkItemPrivacyState
}

func NewPrivacyIdentityStore() *PrivacyIdentityStore {
	return &PrivacyIdentityStore{items: map[string]WorkItemPrivacyState{}}
}

func (s *PrivacyIdentityStore) Get(workItemID string) WorkItemPrivacyState {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if st, ok := s.items[workItemID]; ok {
		return st
	}
	return WorkItemPrivacyState{
		WorkItemID: workItemID,
		Visibility: workitem.VisibilityWorkspace,
		TrustTier:  workitem.TrustTierStandard,
		Members:    []workitem.WorkItemMember{},
	}
}

func (s *PrivacyIdentityStore) Set(st WorkItemPrivacyState) WorkItemPrivacyState {
	s.mu.Lock()
	defer s.mu.Unlock()
	if st.Visibility == "" {
		st.Visibility = workitem.VisibilityWorkspace
	}
	if st.TrustTier == "" {
		st.TrustTier = workitem.TrustTierStandard
	}
	if st.Members == nil {
		st.Members = []workitem.WorkItemMember{}
	}
	s.items[st.WorkItemID] = st
	return st
}

// RegisterPrivacyIdentityRoutes mounts GET/PUT /api/v1/work-items/:id/privacy
// and POST /api/v1/internal/github-broker/credential (Paperclip Wave 6 #1–#3).
func RegisterPrivacyIdentityRoutes(
	api fiber.Router,
	lookup WorkItemLookup,
	store *PrivacyIdentityStore,
	ledger audit.Ledger,
) {
	if api == nil || store == nil {
		return
	}

	api.Get("/work-items/:id/privacy", authz.RequireScope(authz.ScopeWorkItemRead), func(c fiber.Ctx) error {
		p, ok := auth.PrincipalFrom(c)
		if !ok {
			return c.Status(http.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
		}
		if lookup != nil {
			wi, err := lookup.Get(c.Context(), c.Params("id"))
			if err != nil || !p.HasWorkspaceAccess(wi.WorkspaceID) {
				return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "work_item_not_found"})
			}
			st := store.Get(wi.ID)
			if !workitem.CanAccessWorkItem(p.ID, authz.HasAdminFlag(p), wi.CreatedBy, st.Visibility, st.Members) {
				return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "work_item_not_found"})
			}
			return c.JSON(fiber.Map{
				"privacy":     st,
				"constraints": workitem.BuildTrustConstraints(st.TrustTier),
			})
		}
		st := store.Get(c.Params("id"))
		return c.JSON(fiber.Map{
			"privacy":     st,
			"constraints": workitem.BuildTrustConstraints(st.TrustTier),
		})
	})

	api.Put("/work-items/:id/privacy", authz.RequireScope(authz.ScopeWorkItemWrite), func(c fiber.Ctx) error {
		p, ok := auth.PrincipalFrom(c)
		if !ok {
			return c.Status(http.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
		}
		if p.Kind != auth.KindHuman {
			return c.Status(http.StatusForbidden).JSON(fiber.Map{"error": "agent_cannot_modify_privacy"})
		}
		wiID := c.Params("id")
		wsID := "*"
		if lookup != nil {
			wi, err := lookup.Get(c.Context(), wiID)
			if err != nil || !p.HasWorkspaceAccess(wi.WorkspaceID) {
				return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "work_item_not_found"})
			}
			wsID = wi.WorkspaceID
		}
		var body struct {
			Visibility string   `json:"visibility"`
			TrustTier  string   `json:"trust_tier"`
			MemberIDs  []string `json:"member_ids"`
		}
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_json"})
		}
		members := make([]workitem.WorkItemMember, 0, len(body.MemberIDs))
		for _, mid := range body.MemberIDs {
			m := strings.TrimSpace(mid)
			if m != "" {
				members = append(members, workitem.WorkItemMember{
					WorkItemID:  wiID,
					PrincipalID: m,
					Role:        "viewer",
					AddedBy:     p.ID,
				})
			}
		}
		saved := store.Set(WorkItemPrivacyState{
			WorkItemID: wiID,
			Visibility: strings.TrimSpace(body.Visibility),
			TrustTier:  strings.TrimSpace(body.TrustTier),
			Members:    members,
		})
		if ledger != nil {
			_, _ = ledger.Append(c.Context(), audit.Event{
				OccurredAt:  time.Now().UTC(),
				WorkspaceID: wsID,
				PrincipalID: p.ID,
				Action:      "work_item.privacy.update",
				Command:     wiID + ":" + saved.Visibility + ":" + saved.TrustTier,
				Outcome:     "ok",
			})
		}
		return c.JSON(fiber.Map{
			"privacy":     saved,
			"constraints": workitem.BuildTrustConstraints(saved.TrustTier),
		})
	})

	api.Post("/internal/github-broker/credential", func(c fiber.Ctx) error {
		p, ok := auth.PrincipalFrom(c)
		if !ok {
			return c.Status(http.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
		}
		var body struct {
			RunID             string `json:"run_id"`
			WorkItemID        string `json:"work_item_id"`
			TrustTier         string `json:"trust_tier"`
			IdentityContextID string `json:"identity_context_id"`
		}
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_json"})
		}
		tier := strings.TrimSpace(body.TrustTier)
		if tier == "" && body.WorkItemID != "" {
			tier = store.Get(body.WorkItemID).TrustTier
		}
		if tier == workitem.TrustTierLow {
			return c.Status(http.StatusForbidden).JSON(fiber.Map{"error": "low_trust_credential_denied"})
		}
		return c.JSON(fiber.Map{
			"ok":                  true,
			"actor_id":            p.ID,
			"identity_context_id": body.IdentityContextID,
			"author_name":         p.ID,
			"author_email":        p.ID + "@aegis.local",
		})
	})
}
