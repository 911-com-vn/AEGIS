package integration

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Filter is the AND-composed trigger filter map (§5.3).
type Filter map[string]any

var (
	ErrUnknownFilterKey   = errors.New("unknown_filter_key")
	ErrBadMatcher         = errors.New("bad_matcher")
	ErrConflictingMatcher = errors.New("conflicting_matcher")
)

// eventCatalogue is the v1 canonical event catalogue (§5.2).
var eventCatalogue = map[string]map[string]bool{
	"github": {
		"issue_created": true, "issue_labeled": true, "issue_assigned": true,
		"issue_comment_created": true, "pull_request_opened": true, "pull_request_reopened": true,
		"pull_request_synchronize": true, "pull_request_ready_for_review": true,
		"pull_request_labeled": true, "pull_request_assigned": true,
		"pull_request_review_requested": true, "pull_request_review_submitted": true,
		"pull_request_closed": true, "pull_request_merged": true, "push": true,
		"workflow_run_completed": true, "check_suite_completed": true, "commit_status": true,
	},
	"linear": {
		"issue_created": true, "issue_labeled": true, "issue_assigned": true,
		"issue_state_changed": true, "comment_created": true, "agent_session_created": true,
	},
	"slack": {
		"app_mentioned": true, "message_dm": true, "message_channel": true,
		"reaction_added": true, "member_joined_channel": true,
	},
	"webhook":   {"received": true},
	"schedule":  {"cron_fired": true},
	"db_change": {"record_inserted": true, "record_updated": true, "record_deleted": true},
}

// allowedFilterKeys lists v1 filter keys per provider (§5.2). Aliases are
// canonicalised by canonicalFilterKey.
var allowedFilterKeys = map[string]map[string]bool{
	"github": {
		"repos": true, "branches": true, "base_branches": true, "paths": true,
		"labels": true, "authors": true, "assignees": true, "reviewers": true,
		"review_states": true, "workflows": true, "conclusions": true,
		"states": true, "contexts": true, "keywords": true, "skip_bots": true,
	},
	"linear": {
		"team_ids": true, "project_ids": true, "labels": true, "state_ids": true,
		"assignee_ids": true, "creator_ids": true, "mentioned_user_ids": true,
		"issue_ids": true, "keywords": true,
	},
	"slack": {
		"channels": true, "authors": true, "keywords": true, "emojis": true, "members": true,
	},
	"webhook":   {"webhook_ids": true, "payload": true},
	"schedule":  {"schedule": true},
	"db_change": {"table": true, "fields_changed": true, "op": true},
}

var filterKeyAliases = map[string]string{
	"teams": "team_ids", "projects": "project_ids", "states": "state_ids",
	"issues": "issue_ids",
}

func canonicalFilterKey(provider, key string) string {
	if provider == "linear" {
		if c, ok := filterKeyAliases[key]; ok {
			return c
		}
	}
	return key
}

// MatchOptions carries environment-specific filter data.
type MatchOptions struct {
	// SelfBotLogins identifies the factory's own bots for skip_bots="self".
	SelfBotLogins []string
}

// DefaultSelfBotLogins are recognized for skip_bots="self" when no explicit
// list is supplied.
var DefaultSelfBotLogins = []string{"aegis[bot]", "aegis-bot", "aegis-factory[bot]"}

// ValidateFilter rejects unknown keys, bad matchers and unsupported events
// loudly instead of silently passing them (§5.3 rule 7).
func ValidateFilter(provider, event string, f Filter) error {
	events, ok := eventCatalogue[provider]
	if !ok {
		return fmt.Errorf("%w: provider %s", ErrUnsupportedEvent, provider)
	}
	if !events[event] {
		return fmt.Errorf("%w: %s.%s", ErrUnsupportedEvent, provider, event)
	}
	keys, ok := allowedFilterKeys[provider]
	if !ok {
		return fmt.Errorf("%w: provider %s", ErrUnsupportedEvent, provider)
	}
	for key, raw := range f {
		ckey := canonicalFilterKey(provider, key)
		if !keys[ckey] {
			return fmt.Errorf("%w: %s.%s %q", ErrUnknownFilterKey, provider, event, key)
		}
		if ckey == "schedule" {
			continue // opaque schedule descriptor, no matcher semantics
		}
		if ckey == "skip_bots" {
			s, ok := raw.(string)
			if !ok || (s != "all" && s != "self" && s != "none") {
				return fmt.Errorf("%w: skip_bots must be all|self|none", ErrBadMatcher)
			}
			continue
		}
		if isEmptyValue(raw) {
			continue // wildcard
		}
		if ckey == "webhook_ids" {
			list, ok := matcherList(raw, "in")
			if !ok || len(list) != 1 {
				return fmt.Errorf("%w: webhook_ids must contain exactly one name", ErrBadMatcher)
			}
		}
		if err := validateMatcher(raw, ckey == "payload", ckey == "payload"); err != nil {
			return fmt.Errorf("%s: %w", key, err)
		}
	}
	return nil
}

// FilterErrorCode maps filter validation errors to machine codes.
func FilterErrorCode(err error) string {
	switch {
	case errors.Is(err, ErrUnknownFilterKey):
		return "unknown_filter_key"
	case errors.Is(err, ErrBadMatcher):
		return "bad_matcher"
	case errors.Is(err, ErrConflictingMatcher):
		return "conflicting_matcher"
	case errors.Is(err, ErrUnsupportedEvent):
		return "unsupported_event"
	default:
		return "bad_matcher"
	}
}

func isEmptyValue(raw any) bool {
	if raw == nil {
		return true
	}
	switch v := raw.(type) {
	case string:
		return v == ""
	case []any:
		return len(v) == 0
	case []string:
		return len(v) == 0
	case map[string]any:
		return len(v) == 0
	default:
		return false
	}
}

func validateMatcher(raw any, allowContains, payloadRoot bool) error {
	switch v := raw.(type) {
	case string, bool, float64, int, int64, json.Number:
		return nil
	case []any, []string:
		return nil
	case map[string]any:
		_, hasIn := v["in"]
		_, hasNotIn := v["not_in"]
		_, hasExists := v["exists"]
		_, hasContains := v["contains"]
		if !hasIn && !hasNotIn && !hasExists && !hasContains && allowContains {
			// Nested object path under payload (§5.3 rule 6).
			for _, sub := range v {
				if err := validateMatcher(sub, true, false); err != nil {
					return err
				}
			}
			return nil
		}
		ops := 0
		for _, b := range []bool{hasIn, hasNotIn, hasExists, hasContains} {
			if b {
				ops++
			}
		}
		if ops == 0 {
			if len(v) == 0 {
				return nil // {} = wildcard
			}
			return fmt.Errorf("unknown operator in %v", v)
		}
		if ops > 1 {
			if hasIn && hasNotIn {
				return fmt.Errorf("%w: in and not_in", ErrConflictingMatcher)
			}
			return fmt.Errorf("multiple operators in %v", v)
		}
		if hasIn || hasNotIn {
			val := v["in"]
			if hasNotIn {
				val = v["not_in"]
			}
			if !isStringList(val) {
				return fmt.Errorf("in/not_in expects a list")
			}
			// Check intra-matcher conflict between in and not_in when both map
			// keys are present (normalised by ValidateMatcherConflict).
			return nil
		}
		if hasExists {
			if _, ok := v["exists"].(bool); !ok {
				return fmt.Errorf("exists expects a bool")
			}
			return nil
		}
		if !allowContains {
			return fmt.Errorf("contains only supported under payload")
		}
		if _, ok := v["contains"].(string); !ok {
			return fmt.Errorf("contains expects a string")
		}
		return nil
	default:
		return fmt.Errorf("unsupported matcher type %T", raw)
	}
}

func isStringList(v any) bool {
	switch v.(type) {
	case []any:
		return true
	case []string:
		return true
	default:
		return false
	}
}

func matcherList(raw any, op string) ([]string, bool) {
	if m, ok := raw.(map[string]any); ok {
		v, exists := m[op]
		if !exists {
			return nil, false
		}
		return toStringList(v), true
	}
	return toStringList(raw), true
}

func toStringList(v any) []string {
	switch t := v.(type) {
	case nil:
		return nil
	case string:
		return []string{t}
	case []string:
		return t
	case []any:
		out := make([]string, 0, len(t))
		for _, item := range t {
			if item == nil {
				continue
			}
			out = append(out, fmt.Sprint(item))
		}
		return out
	default:
		return []string{fmt.Sprint(v)}
	}
}

// Match evaluates every key in f with AND semantics (§5.3).
func Match(provider, event string, f Filter, ev Event) (bool, error) {
	return MatchWithOptions(provider, event, f, ev, MatchOptions{})
}

// MatchWithOptions is Match with explicit self-bot identification.
func MatchWithOptions(provider, event string, f Filter, ev Event, opts MatchOptions) (bool, error) {
	if err := ValidateFilter(provider, event, f); err != nil {
		return false, err
	}
	if event != ev.EventName() {
		return false, nil
	}
	obj := jsonMap(ev.Data)
	if provider == "github" {
		skip := "all"
		if raw, ok := f["skip_bots"]; ok && raw != nil {
			skip, _ = raw.(string)
		}
		if skipBots(obj, skip, ev, opts) {
			return false, nil
		}
	}
	for key, raw := range f {
		ckey := canonicalFilterKey(provider, key)
		if ckey == "skip_bots" || ckey == "schedule" || isEmptyValue(raw) {
			continue
		}
		if ckey == "payload" {
			ok, err := matchNestedPayload(raw, ev.Data)
			if err != nil || !ok {
				return false, err
			}
			continue
		}
		if ckey == "keywords" {
			text, _ := extractValues(provider, event, ckey, ev)
			if !matchKeywords(raw, text) {
				return false, nil
			}
			continue
		}
		inVals, notInVals := extractValues(provider, event, ckey, ev)
		if m, ok := raw.(map[string]any); ok {
			if _, hasIn := m["in"]; hasIn {
				if _, hasNotIn := m["not_in"]; hasNotIn {
					return false, fmt.Errorf("%w: in and not_in", ErrConflictingMatcher)
				}
			}
		}
		ok, err := matchValues(raw, inVals, notInVals)
		if err != nil || !ok {
			return false, err
		}
	}
	return true, nil
}

func skipBots(obj map[string]any, mode string, ev Event, opts MatchOptions) bool {
	if mode == "none" {
		return false
	}
	sender := jsonMap(obj["sender"])
	login := jsonString(sender, "login")
	if login == "" {
		// Authors fallback for status/push events.
		login = jsonString(obj, "username")
	}
	isBot := jsonString(sender, "type") == "Bot" || strings.HasSuffix(strings.ToLower(login), "[bot]")
	if !isBot {
		return false
	}
	if mode == "all" {
		return true
	}
	// mode == "self"
	logins := append([]string(nil), opts.SelfBotLogins...)
	if len(logins) == 0 {
		logins = append(logins, DefaultSelfBotLogins...)
	}
	for _, self := range logins {
		if strings.EqualFold(login, self) {
			return true
		}
	}
	return false
}

func matchValues(raw any, inVals, notInVals []string) (bool, error) {
	if m, ok := raw.(map[string]any); ok {
		if exists, ok := m["exists"].(bool); ok {
			return (len(inVals) > 0) == exists, nil
		}
		if list, ok := m["in"]; ok {
			return anyOverlap(toStringList(list), inVals), nil
		}
		if list, ok := m["not_in"]; ok {
			return !anyOverlap(toStringList(list), notInVals), nil
		}
		if sub, ok := m["contains"]; ok {
			want, _ := sub.(string)
			for _, v := range inVals {
				if strings.Contains(v, want) {
					return true, nil
				}
			}
			return false, nil
		}
		if len(m) == 0 {
			return true, nil
		}
		return false, fmt.Errorf("%w: unknown operator", ErrBadMatcher)
	}
	want := toStringList(raw)
	if len(want) == 0 {
		return true, nil
	}
	return anyOverlap(want, inVals), nil
}

func anyOverlap(want, have []string) bool {
	for _, w := range want {
		for _, h := range have {
			if w == h {
				return true
			}
		}
	}
	return false
}

func matchKeywords(raw any, text []string) bool {
	joined := strings.ToLower(strings.Join(text, "\n"))
	for _, kw := range toStringList(raw) {
		if kw == "" || strings.Contains(joined, strings.ToLower(kw)) {
			return true
		}
	}
	return false
}

// matchNestedPayload walks a nested JSON pattern (§5.3 rule 6).
func matchNested(pattern any, node any) (bool, error) {
	if m, ok := pattern.(map[string]any); ok {
		// Operator object at a leaf.
		if hasMatcherOp(m) {
			var vals []string
			switch t := node.(type) {
			case nil:
			case []any:
				for _, v := range t {
					vals = append(vals, fmt.Sprint(v))
				}
			case map[string]any:
				for _, v := range t {
					vals = append(vals, fmt.Sprint(v))
				}
			default:
				vals = []string{fmt.Sprint(t)}
			}
			if in, ok := m["in"]; ok {
				return anyOverlap(toStringList(in), vals), nil
			}
			if notIn, ok := m["not_in"]; ok {
				return !anyOverlap(toStringList(notIn), vals), nil
			}
			if ex, ok := m["exists"].(bool); ok {
				return (node != nil) == ex, nil
			}
			if sub, ok := m["contains"].(string); ok {
				for _, v := range vals {
					if strings.Contains(v, sub) {
						return true, nil
					}
				}
				return false, nil
			}
		}
		obj, ok := node.(map[string]any)
		if !ok {
			return false, nil
		}
		for k, sub := range m {
			if strings.Contains(k, ".") {
				// dotted path segment
				cur := any(obj)
				parts := strings.Split(k, ".")
				found := true
				for _, p := range parts {
					mm, ok := cur.(map[string]any)
					if !ok {
						found = false
						break
					}
					cur, ok = mm[p]
					if !ok {
						found = false
						break
					}
				}
				if !found {
					return false, nil
				}
				ok2, err := matchNested(sub, cur)
				if err != nil || !ok2 {
					return false, err
				}
				continue
			}
			child, exists := obj[k]
			if !exists {
				return false, nil
			}
			ok2, err := matchNested(sub, child)
			if err != nil || !ok2 {
				return false, err
			}
		}
		return true, nil
	}
	if list, ok := pattern.([]any); ok {
		var vals []string
		switch t := node.(type) {
		case []any:
			for _, v := range t {
				vals = append(vals, fmt.Sprint(v))
			}
		default:
			vals = []string{fmt.Sprint(node)}
		}
		return anyOverlap(toStringList(list), vals), nil
	}
	if node == nil {
		return false, nil
	}
	return fmt.Sprint(node) == fmt.Sprint(pattern), nil
}

func hasMatcherOp(m map[string]any) bool {
	for k := range m {
		switch k {
		case "in", "not_in", "exists", "contains":
			return true
		}
	}
	return false
}

func matchNestedPayload(raw any, payload json.RawMessage) (bool, error) {
	var node any
	if len(payload) > 0 {
		if err := json.Unmarshal(payload, &node); err != nil {
			return false, fmt.Errorf("%w: invalid payload", ErrBadMatcher)
		}
	}
	return matchNested(raw, node)
}

// extractValues returns the event values for an in-matcher and a not_in-matcher.
// For GitHub issue_labeled / pull_request_labeled, in considers only the newly
// added label while not_in considers all current labels (§5.3 rule 5).
func extractValues(provider, event, key string, ev Event) ([]string, []string) {
	obj := jsonMap(ev.Data)
	data := jsonMap(obj["data"])
	var vals []string
	add := func(s string) {
		if s != "" {
			vals = append(vals, s)
		}
	}
	switch provider {
	case "github":
		issue := jsonMap(obj["issue"])
		pr := jsonMap(obj["pull_request"])
		review := jsonMap(obj["review"])
		comment := jsonMap(obj["comment"])
		repo := jsonMap(obj["repository"])
		sender := jsonMap(obj["sender"])
		wfr := jsonMap(obj["workflow_run"])
		cs := jsonMap(obj["check_suite"])
		base := jsonMap(pr["base"])
		head := jsonMap(pr["head"])
		user := jsonMap(issue["user"])
		if len(user) == 0 {
			user = jsonMap(pr["user"])
		}
		if len(user) == 0 {
			user = jsonMap(comment["user"])
		}
		if len(user) == 0 {
			user = jsonMap(review["user"])
		}
		switch key {
		case "repos":
			add(jsonString(repo, "full_name"))
			if len(base) > 0 {
				add(jsonString(jsonMap(base["repo"]), "full_name"))
			}
		case "branches":
			if ref := jsonString(obj, "ref"); strings.HasPrefix(ref, "refs/heads/") {
				add(strings.TrimPrefix(ref, "refs/heads/"))
			}
			add(jsonString(head, "ref"))
			add(jsonString(wfr, "head_branch"))
		case "base_branches":
			add(jsonString(base, "ref"))
		case "paths":
			for _, item := range toStringList(obj["committed"]) {
				add(item)
			}
			for _, c := range asMapSlice(obj["commits"]) {
				for _, field := range []string{"added", "modified", "removed"} {
					for _, p := range toStringList(c[field]) {
						add(p)
					}
				}
			}
		case "labels":
			if event == "issue_labeled" || event == "pull_request_labeled" {
				added := jsonString(jsonMap(obj["label"]), "name")
				current := labelNames(issue["labels"])
				if len(current) == 0 {
					current = labelNames(pr["labels"])
				}
				if added != "" {
					return []string{added}, current
				}
				return current, current
			}
			vals = labelNames(issue["labels"])
			vals = append(vals, labelNames(pr["labels"])...)
		case "authors":
			add(jsonString(sender, "login"))
			add(jsonString(user, "login"))
			add(jsonString(jsonMap(review["user"]), "login"))
		case "assignees":
			for _, a := range asMapSlice(issue["assignees"]) {
				add(jsonString(a, "login"))
			}
			for _, a := range asMapSlice(pr["assignees"]) {
				add(jsonString(a, "login"))
			}
			add(jsonString(jsonMap(obj["assignee"]), "login"))
		case "reviewers":
			for _, a := range asMapSlice(obj["requested_reviewers"]) {
				add(jsonString(a, "login"))
			}
			for _, a := range asMapSlice(pr["requested_reviewers"]) {
				add(jsonString(a, "login"))
			}
			add(jsonString(jsonMap(review["user"]), "login"))
		case "review_states":
			add(jsonString(review, "state"))
		case "workflows":
			add(jsonString(wfr, "name"))
			add(jsonString(jsonMap(obj["workflow"]), "name"))
			add(jsonString(jsonMap(cs["app"]), "name"))
		case "conclusions":
			add(jsonString(wfr, "conclusion"))
			add(jsonString(cs, "conclusion"))
		case "states":
			add(jsonString(obj, "state"))
			add(jsonString(cs, "state"))
		case "contexts":
			add(jsonString(obj, "context"))
		case "keywords":
			for _, s := range []string{
				jsonString(issue, "title"), jsonString(issue, "body"),
				jsonString(pr, "title"), jsonString(pr, "body"),
				jsonString(comment, "body"), jsonString(review, "body"),
			} {
				add(s)
			}
		}
	case "linear":
		issue := jsonMap(data["issue"])
		comment := jsonMap(data["comment"])
		first := func(keys ...string) string {
			for _, k := range keys {
				if v := jsonString(data, k); v != "" {
					return v
				}
				if v := jsonString(issue, k); v != "" {
					return v
				}
				if v := jsonString(obj, k); v != "" {
					return v
				}
			}
			return ""
		}
		switch key {
		case "team_ids":
			add(first("teamId"))
		case "project_ids":
			add(first("projectId"))
		case "labels":
			for _, l := range toStringList(data["labelIds"]) {
				add(l)
			}
			for _, l := range toStringList(issue["labelIds"]) {
				add(l)
			}
			for _, l := range asMapSlice(data["labels"]) {
				add(jsonString(l, "id"))
				add(jsonString(l, "name"))
			}
		case "state_ids":
			add(first("stateId"))
			add(jsonString(jsonMap(data["state"]), "id"))
		case "assignee_ids":
			add(first("assigneeId"))
		case "creator_ids":
			add(first("creatorId", "userId"))
			add(jsonString(comment, "userId"))
		case "mentioned_user_ids":
			for _, u := range toStringList(data["mentionedUserIds"]) {
				add(u)
			}
		case "issue_ids":
			add(first("id"))
			add(jsonString(comment, "issueId"))
		case "keywords":
			for _, s := range []string{
				jsonString(data, "title"), jsonString(data, "body"), jsonString(data, "content"),
				jsonString(issue, "title"), jsonString(issue, "description"),
				jsonString(comment, "body"),
			} {
				add(s)
			}
		}
	case "slack":
		evObj := jsonMap(obj["event"])
		item := jsonMap(evObj["item"])
		switch key {
		case "channels":
			add(jsonString(evObj, "channel"))
			add(jsonString(item, "channel"))
		case "authors":
			add(jsonString(evObj, "user"))
			add(jsonString(evObj, "item_user"))
			add(jsonString(evObj, "member"))
		case "keywords":
			add(jsonString(evObj, "text"))
		case "emojis":
			add(jsonString(evObj, "reaction"))
			add(jsonString(item, "reaction"))
		case "members":
			add(jsonString(evObj, "user"))
			add(jsonString(evObj, "member"))
		}
	case "webhook":
		if key == "webhook_ids" {
			name := ev.WebhookName
			if name == "" {
				name = ev.Source
			}
			add(name)
		}
	}
	return vals, vals
}

func labelNames(raw any) []string {
	out := []string{}
	for _, l := range asMapSlice(raw) {
		if name := jsonString(l, "name"); name != "" {
			out = append(out, name)
		}
	}
	return out
}

func asMapSlice(raw any) []map[string]any {
	list, ok := raw.([]any)
	if !ok {
		return nil
	}
	out := make([]map[string]any, 0, len(list))
	for _, item := range list {
		if m, ok := item.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}
