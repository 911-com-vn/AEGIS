package worker

import (
	"fmt"
	"regexp"
)

// F17-Δ10 #78: Require exact 40-hex commit SHA when installing skills from GitHub.

var reFullCommitSHA = regexp.MustCompile(`^[0-9a-f]{40}$`)

func ValidateGitHubSkillPin(repo, commitSHA string) error {
	if repo == "" || !reFullCommitSHA.MatchString(commitSHA) {
		return fmt.Errorf("github skill source %q requires pinned 40-hex commit SHA", repo)
	}
	return nil
}
