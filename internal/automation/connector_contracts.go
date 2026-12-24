package automation

import "strings"

// F17-Δ9 #66: Unified connector contract registry across chat & forge providers.

var SupportedConnectorKinds = map[string]bool{
	"slack": true, "discord": true, "telegram": true, "lark": true,
	"jira": true, "linear": true, "github": true, "gitlab": true,
	"azure_devops": true, "bitbucket": true, "gmail": true,
}

func IsSupportedConnectorKind(kind string) bool {
	return SupportedConnectorKinds[strings.ToLower(strings.TrimSpace(kind))]
}
