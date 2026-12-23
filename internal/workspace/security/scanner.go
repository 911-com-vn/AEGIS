package security

import (
	"bufio"
	"context"
	"fmt"
	"regexp"
	"strings"
)

// Scanner is the readonly analysis surface. Implementations must never write
// to the worktree.
type Scanner interface {
	Profile() string
	Scan(ctx context.Context, workspaceID string, files map[string]string) ([]FindingInput, error)
}

// StaticRule examines one in-memory file (no filesystem writes).
type StaticRule interface {
	ID() string
	Severity() string
	Title() string
	Description() string
	Match(line string) bool
}

type regexRule struct {
	id, severity, title, description string
	re                               *regexp.Regexp
}

func (r regexRule) ID() string          { return r.id }
func (r regexRule) Severity() string    { return r.severity }
func (r regexRule) Title() string       { return r.title }
func (r regexRule) Description() string { return r.description }
func (r regexRule) Match(line string) bool {
	return r.re.MatchString(line)
}

// DefaultRules is the deterministic readonly rule set (no AI tokens, no writes).
var DefaultRules = []StaticRule{
	regexRule{
		id: "sec.hardcoded_secret", severity: "critical",
		title: "Hardcoded credential",
		description: "A credential literal appears in source; move it to a secret_ref.",
		re: regexp.MustCompile(`(?i)(api[_-]?key|secret|token|password)\s*[:=]{1,2}\s*["'](ghp_|sk-|AKIA|xoxb-|eyJ)[A-Za-z0-9_\-]{12,}`),
	},
	regexRule{
		id: "sec.dynamic_eval", severity: "high",
		title: "Dynamic code execution",
		description: "eval/exec/os.system executes untrusted input.",
		re: regexp.MustCompile(`\b(eval|exec)\s*\(|os\.system\s*\(`),
	},
	regexRule{
		id: "sec.sql_concat", severity: "high",
		title: "SQL string concatenation",
		description: "Build SQL with parameters instead of concatenating user input.",
		re: regexp.MustCompile(`(?i)"(SELECT|DELETE|UPDATE|INSERT)[^"]*"\s*(\+|%|\bfmt\.Sprintf)`),
	},
	regexRule{
		id: "sec.insecure_tls", severity: "medium",
		title: "TLS verification disabled",
		description: "InsecureSkipVerify disables certificate validation.",
		re: regexp.MustCompile(`InsecureSkipVerify\s*:\s*true`),
	},
	regexRule{
		id: "sec.plaintext_http", severity: "medium",
		title: "Plaintext outbound HTTP",
		description: "Use HTTPS for outbound requests.",
		re: regexp.MustCompile(`http://[a-zA-Z0-9.-]+\.[a-zA-Z]{2,}`),
	},
	regexRule{
		id: "sec.weak_hash", severity: "low",
		title: "Weak hash function",
		description: "MD5/SHA1 are unsuitable for security-sensitive hashing.",
		re: regexp.MustCompile(`\b(md5|sha1)\s*\(`),
	},
}

// ReadonlyScanner analyzes in-memory file contents only. Profile is immutable
// and enforced at construction and at Scan time (R34).
type ReadonlyScanner struct {
	profile string
	rules   []StaticRule
}

func NewReadonlyScanner(rules []StaticRule) (*ReadonlyScanner, error) {
	if len(rules) == 0 {
		rules = DefaultRules
	}
	return &ReadonlyScanner{profile: ProfileReadonly, rules: rules}, nil
}

func (s *ReadonlyScanner) Profile() string { return s.profile }

func (s *ReadonlyScanner) Scan(_ context.Context, workspaceID string, files map[string]string) ([]FindingInput, error) {
	if s == nil || s.profile != ProfileReadonly {
		return nil, ErrReadonlyViolation
	}
	if workspaceID == "" {
		return nil, ErrInvalidInput
	}
	out := []FindingInput{}
	paths := make([]string, 0, len(files))
	for path := range files {
		paths = append(paths, path)
	}
	sortStrings(paths)
	for _, path := range paths {
		scanner := bufio.NewScanner(strings.NewReader(files[path]))
		lineNo := 0
		for scanner.Scan() {
			lineNo++
			line := scanner.Text()
			for _, rule := range s.rules {
				if !validSeverity(rule.Severity()) {
					return nil, fmt.Errorf("%w: invalid severity %q", ErrInvalidInput, rule.Severity())
				}
				if rule.Match(line) {
					out = append(out, FindingInput{
						Severity: rule.Severity(), RuleID: rule.ID(),
						Title: rule.Title(), Description: rule.Description(),
						FilePath: path, LineNo: lineNo,
					})
				}
			}
		}
		if err := scanner.Err(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}
