package metrics

import (
	"strings"
	"time"
)

// PRLinkInput is the `pr_link` artifact metadata (F20-D5, F19 contract).
type PRLinkInput struct {
	Repo        string
	Number      int
	URL         string
	WorkItemID  string
	ImprovementID string
	Branch      string
	HeadSHA     string
	Title       string
}

// ClassifyActor derives actor_type from normalized GitHub actor payload
// (§5.2): bot if user.type=Bot or login ends with [bot]; agent if login is in
// x-aegis.metrics.agentLogins; otherwise human.
func ClassifyActor(login, userType string, agentLogins []string) string {
	if strings.EqualFold(userType, "Bot") || strings.HasSuffix(strings.ToLower(login), "[bot]") {
		return "bot"
	}
	for _, a := range agentLogins {
		if strings.EqualFold(a, login) && login != "" {
			return "agent"
		}
	}
	return "human"
}

// ApplyPREvent applies one normalized F19 PR event idempotently by dedupe_key.
// It returns false when the event was already present. first_human_review_at is
// set only from the first human review_submitted (never review_requested, bots
// or agents).
func ApplyPREvent(pr *PullRequest, ev PREvent, agentLogins []string) bool {
	if pr == nil || ev.DedupeKey == "" {
		return false
	}
	for _, old := range pr.Events {
		if old.DedupeKey == ev.DedupeKey {
			return false
		}
	}
	if ev.ActorType == "" {
		ev.ActorType = ClassifyActor(ev.Actor, "", agentLogins)
	}
	if ev.OccurredAt.IsZero() {
		ev.OccurredAt = time.Now().UTC()
	}
	pr.Events = append(pr.Events, ev)
	switch ev.Kind {
	case "opened", "reopened":
		if pr.OpenedAt == nil || ev.OccurredAt.Before(*pr.OpenedAt) {
			t := ev.OccurredAt
			pr.OpenedAt = &t
		}
		if ev.Kind == "reopened" {
			pr.State = "open"
		}
		pr.LastActivityAt = &ev.OccurredAt
	case "review_requested":
		if pr.FirstReviewAt == nil || ev.OccurredAt.Before(*pr.FirstReviewAt) {
			t := ev.OccurredAt
			pr.FirstReviewAt = &t
		}
	case "review_submitted":
		if pr.FirstReviewAt == nil || ev.OccurredAt.Before(*pr.FirstReviewAt) {
			t := ev.OccurredAt
			pr.FirstReviewAt = &t
		}
		if ev.ActorType == "human" && pr.FirstHumanReviewAt == nil {
			t := ev.OccurredAt
			pr.FirstHumanReviewAt = &t
		}
		pr.LastActivityAt = &ev.OccurredAt
	case "comment", "synchronize":
		pr.LastActivityAt = &ev.OccurredAt
	case "merged":
		pr.State = "merged"
		t := ev.OccurredAt
		pr.MergedAt = &t
		pr.LastActivityAt = &t
		if sha, ok := ev.Payload["merge_commit_sha"].(string); ok {
			pr.MergeCommitSHA = sha
		}
	case "closed":
		if pr.MergedAt == nil {
			pr.State = "closed"
		}
		t := ev.OccurredAt
		pr.ClosedAt = &t
		pr.LastActivityAt = &t
	}
	return true
}

// UpsertPRLink applies a pr_link artifact idempotently by (repo, number).
// Attribution prefers pr_link over branch / trailer fallbacks.
func UpsertPRLink(prs []PullRequest, in PRLinkInput, openedAt time.Time) (PullRequest, bool) {
	if in.Repo == "" || in.Number <= 0 {
		return PullRequest{}, false
	}
	for _, pr := range prs {
		if pr.Repo == in.Repo && pr.Number == in.Number {
			if in.WorkItemID != "" {
				pr.WorkItemID = in.WorkItemID
			}
			if in.ImprovementID != "" {
				pr.ImprovementID = in.ImprovementID
			}
			if in.Branch != "" {
				pr.HeadBranch = in.Branch
			}
			if in.HeadSHA != "" {
				pr.HeadSHA = in.HeadSHA
			}
			if in.URL != "" {
				pr.URL = in.URL
			}
			return pr, false
		}
	}
	if openedAt.IsZero() {
		openedAt = time.Now().UTC()
	}
	pr := PullRequest{
		ID:          "pr_link:" + in.Repo + "#" + itoa(in.Number),
		Repo:        in.Repo,
		Number:      in.Number,
		URL:         in.URL,
		Title:       in.Title,
		State:       "open",
		WorkItemID:  in.WorkItemID,
		ImprovementID: in.ImprovementID,
		HeadBranch:  in.Branch,
		HeadSHA:     in.HeadSHA,
		OpenedAt:    &openedAt,
		Events:      []PREvent{},
	}
	return pr, true
}

// DetectRevert identifies the original PR reverted by `merged`: title
// `Revert "..."` or body `This reverts commit <sha>` matching merge_commit_sha
// or head_sha prefix within the same repo.
func DetectRevert(merged PullRequest, candidates []PullRequest, body string) (string, time.Time) {
	if merged.MergedAt == nil || strings.TrimSpace(merged.Title) == "" {
		return "", time.Time{}
	}
	isRevertTitle := strings.HasPrefix(strings.TrimSpace(merged.Title), "Revert \"")
	idx := strings.Index(body, "This reverts commit ")
	revertSHA := ""
	if idx >= 0 {
		rest := strings.TrimSpace(body[idx+len("This reverts commit "):])
		if len(rest) >= 7 {
			revertSHA = rest[:7]
		}
	}
	if !isRevertTitle && revertSHA == "" {
		return "", time.Time{}
	}
	for _, c := range candidates {
		if c.Repo != merged.Repo || c.ID == merged.ID || c.MergedAt == nil {
			continue
		}
		if isRevertTitle && strings.Contains(merged.Title, c.Title) {
			return c.Repo + "#" + itoa(c.Number), *merged.MergedAt
		}
		if revertSHA != "" && (strings.HasPrefix(c.MergeCommitSHA, revertSHA) || strings.HasPrefix(c.HeadSHA, revertSHA)) {
			return c.Repo + "#" + itoa(c.Number), *merged.MergedAt
		}
	}
	return "", time.Time{}
}
