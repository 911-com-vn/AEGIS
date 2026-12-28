package integration

import (
	"context"
	"errors"
	"regexp"
	"strings"

	"github.com/aegis/aegis/internal/factory/workitem"
)

// MergeInput is the normalized GitHub pull_request closed/merged event data.
type MergeInput struct {
	WorkspaceID    string
	FactoryID      string
	Merged         bool
	Repo           string
	PRNumber       int
	PRURL          string
	HeadRef        string
	Body           string
	MergeCommitSHA string
}

// ArtifactLookup resolves an F20 artifact kind='pr_link' (priority 1, §7.3).
type ArtifactLookup interface {
	FindPRLink(ctx context.Context, repo string, number int) (string, bool, error)
}

// ScopedArtifactLookup restricts pr_link lookup to the verified workspace/factory.
type ScopedArtifactLookup interface {
	FindPRLinkScoped(ctx context.Context, workspaceID, factoryID, repo string, number int) (string, bool, error)
}

// WorkItemLookup resolves a work item from source_ref / result (priority 4).
type WorkItemLookup interface {
	FindByGithubPR(ctx context.Context, repo string, number int, prURL string) ([]string, error)
}

// ScopedWorkItemLookup restricts GitHub PR lookup to the verified workspace/factory.
type ScopedWorkItemLookup interface {
	FindByGithubPRScoped(ctx context.Context, workspaceID, factoryID, repo string, number int, prURL string) ([]string, error)
}

// MergeNotifier is implemented by F16 workitem.Service.OnMergeNotification.
type MergeNotifier interface {
	OnMergeNotification(ctx context.Context, n workitem.MergeNotification) error
}

var (
	reBranchWorkItem  = regexp.MustCompile(`aegis/wi_([A-Za-z0-9_]{4,})`)
	reTrailerWorkItem = regexp.MustCompile(`(?im)^AEGIS-Work-Item:\s*(wi_[A-Za-z0-9_]{4,})\s*$`)
)

// MergeHandler resolves the target work item by documented priority and calls
// F16 OnMergeNotification ONLY when merged=true (D19.7). It never calls any
// merge API: merge authority belongs to the repository / branch protection.
type MergeHandler struct {
	Artifacts        ArtifactLookup
	WorkItems        WorkItemLookup
	Notifier         MergeNotifier
	PostMergeWatcher func(ctx context.Context, in MergeInput, workItemID string)
}

// Handle returns one of "ignored", "done" or "ambiguous".
func (h *MergeHandler) Handle(ctx context.Context, in MergeInput) (string, error) {
	if h == nil || h.Notifier == nil || !in.Merged {
		return "ignored", nil // unmerged close is a strict no-op (D19.7)
	}
	id, candidates, err := h.resolve(ctx, in)
	if err != nil {
		return "ignored", err
	}
	if len(candidates) > 1 {
		return "ambiguous", errors.New("ambiguous_work_item")
	}
	if id == "" {
		return "ignored", nil
	}
	err = h.Notifier.OnMergeNotification(ctx, workitem.MergeNotification{
		WorkItemID:     id,
		WorkspaceID:    in.WorkspaceID,
		FactoryID:      in.FactoryID,
		Repo:           in.Repo,
		PRURL:          in.PRURL,
		PRNumber:       in.PRNumber,
		MergeCommitSHA: in.MergeCommitSHA,
	})
	if errors.Is(err, workitem.ErrNotFound) {
		return "ignored", nil
	}
	if err != nil {
		return "ignored", err
	}
	if h.PostMergeWatcher != nil {
		h.PostMergeWatcher(ctx, in, id)
	}
	return "done", nil
}

func (h *MergeHandler) resolve(ctx context.Context, in MergeInput) (string, []string, error) {
	// Priority 1: F20 artifact pr_link.
	if h.Artifacts != nil {
		if scoped, ok := h.Artifacts.(ScopedArtifactLookup); ok && in.WorkspaceID != "" {
			if id, found, err := scoped.FindPRLinkScoped(ctx, in.WorkspaceID, in.FactoryID, in.Repo, in.PRNumber); err != nil {
				return "", nil, err
			} else if found && id != "" {
				return id, []string{id}, nil
			}
		} else if id, ok, err := h.Artifacts.FindPRLink(ctx, in.Repo, in.PRNumber); err != nil {
			return "", nil, err
		} else if ok && id != "" {
			return id, []string{id}, nil
		}
	}
	// Priority 2: branch aegis/wi_<id>.
	if m := reBranchWorkItem.FindStringSubmatch(in.HeadRef); len(m) == 2 {
		id := "wi_" + m[1]
		return id, []string{id}, nil
	}
	// Priority 3: PR body trailer AEGIS-Work-Item: wi_...
	if m := reTrailerWorkItem.FindStringSubmatch(in.Body); len(m) == 2 {
		id := m[1]
		return id, []string{id}, nil
	}
	// Priority 4: work_items.source='github' + source_ref / result pr_url.
	if h.WorkItems != nil {
		var ids []string
		var err error
		if scoped, ok := h.WorkItems.(ScopedWorkItemLookup); ok && in.WorkspaceID != "" {
			ids, err = scoped.FindByGithubPRScoped(ctx, in.WorkspaceID, in.FactoryID, in.Repo, in.PRNumber, in.PRURL)
		} else {
			ids, err = h.WorkItems.FindByGithubPR(ctx, in.Repo, in.PRNumber, in.PRURL)
		}
		if err != nil {
			return "", nil, err
		}
		seen := map[string]bool{}
		unique := []string{}
		for _, id := range ids {
			if id != "" && !seen[id] {
				seen[id] = true
				unique = append(unique, id)
			}
		}
		if len(unique) == 1 {
			return unique[0], unique, nil
		}
		return "", unique, nil
	}
	return "", nil, nil
}

// ParseMergeInput extracts merge fields from a normalized GitHub PR event.
func ParseMergeInput(ev Event) MergeInput {
	obj := jsonMap(ev.Data)
	pr := jsonMap(obj["pull_request"])
	repo := jsonString(jsonMap(obj["repository"]), "full_name")
	number := jsonInt(pr, "number")
	prURL := jsonString(pr, "html_url")
	head := jsonMap(pr["head"])
	return MergeInput{
		Merged:         ev.Merged || boolValue(pr, "merged"),
		Repo:           repo,
		PRNumber:       number,
		PRURL:          prURL,
		HeadRef:        jsonString(head, "ref"),
		Body:           jsonString(pr, "body"),
		MergeCommitSHA: jsonString(obj, "merge_commit_sha"),
	}
}

// IsUnknownSourceError reports an unknown source from the adapter registry.
func IsUnknownSourceError(err error) bool {
	return errors.Is(err, ErrUnknownSource) || errors.Is(err, ErrDisabledSource) || strings.Contains(err.Error(), "not_implemented")
}
