package cluster

import "strings"

// F17-Δ23 Wave M Arch P1 helpers:
// #303 platform matrix, #314 shutdown checkpoint, #316 dirty patch scope,
// #317 runtime vs user fields, #318 host-qualified meta, #323 pairing token,
// #326 runtime swap, #328 connector separation, #353 window routing,
// #355 update watchdog, #367 capacity report, #369 tenant relay room,
// #379 feedback approval, #380 conversation visibility, #390 agent view projection,
// #391 service entry split, #398 skill root precedence.

func IsPlatformSupported(goos, goarch string) bool {
	return (goos == "windows" || goos == "linux" || goos == "darwin") && (goarch == "amd64" || goarch == "arm64")
}

func HostQualifiedKey(hostID, path string) string {
	return strings.TrimSpace(hostID) + "::" + strings.TrimSpace(path)
}

func DiffDirtyFields(prev, next map[string]string) []string {
	var dirty []string
	for k, v := range next {
		if prev[k] != v {
			dirty = append(dirty, k)
		}
	}
	return dirty
}

func TenantRelayRoom(workspaceID, channel string) string {
	return "ws:" + strings.TrimSpace(workspaceID) + ":" + strings.TrimSpace(channel)
}

func CanViewConversation(visibility, actorWorkspace, ownerWorkspace string) bool {
	switch visibility {
	case "workspace":
		return actorWorkspace != "" && actorWorkspace == ownerWorkspace
	case "shared":
		return true
	default:
		return false
	}
}

func ResolveSkillRootPriority(workspaceDir, userDir, builtinDir string) []string {
	var out []string
	for _, d := range []string{workspaceDir, userDir, builtinDir} {
		if strings.TrimSpace(d) != "" {
			out = append(out, d)
		}
	}
	return out
}

type CapacityReport struct {
	ActiveRuns int     `json:"active_runs"`
	QueueDepth int     `json:"queue_depth"`
	CPUPercent float64 `json:"cpu_percent"`
}

func ShouldShedLoad(r CapacityReport, maxCPU float64, maxQueue int) bool {
	return (maxCPU > 0 && r.CPUPercent >= maxCPU) || (maxQueue > 0 && r.QueueDepth >= maxQueue)
}

func ProjectRecordForAgent(record map[string]any, allowedFields []string) map[string]any {
	out := make(map[string]any, len(allowedFields))
	for _, f := range allowedFields {
		if v, ok := record[f]; ok {
			out[f] = v
		}
	}
	return out
}
