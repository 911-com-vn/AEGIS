package integration

import "strings"

// F17-Δ10 #87: Forge provider auto-detection from git remote URL.

func DetectForgeProvider(remoteURL string) string {
	u := strings.ToLower(strings.TrimSpace(remoteURL))
	switch {
	case strings.Contains(u, "github.com"):
		return "github"
	case strings.Contains(u, "gitlab"):
		return "gitlab"
	case strings.Contains(u, "dev.azure.com") || strings.Contains(u, "visualstudio.com"):
		return "azure_devops"
	case strings.Contains(u, "bitbucket"):
		return "bitbucket"
	case strings.Contains(u, "gitea"):
		return "gitea"
	default:
		return "unknown"
	}
}
