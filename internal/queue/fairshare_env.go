package queue

import (
	"strconv"
	"strings"
)

const deptDefault = "dpt_default"

// ParseDeptRoster splits AEGIS_FAIRSHARE_DEPTS CSV and always appends
// dpt_default if missing. Empty input yields []string{"dpt_default"}.
func ParseDeptRoster(csv string) []string {
	seen := map[string]bool{}
	var out []string
	for _, part := range strings.Split(csv, ",") {
		d := strings.TrimSpace(part)
		if d == "" || !reDeptID.MatchString(d) || seen[d] {
			continue
		}
		seen[d] = true
		out = append(out, d)
	}
	if !seen[deptDefault] {
		out = append(out, deptDefault)
	}
	if len(out) == 0 {
		return []string{deptDefault}
	}
	return out
}

// ParseDeptWeights parses AEGIS_FAIRSHARE_WEIGHTS as dpt_eng=3,dpt_ops=1.
// Invalid pairs and non-positive weights are skipped.
func ParseDeptWeights(csv string) map[string]int {
	out := map[string]int{}
	if strings.TrimSpace(csv) == "" {
		return out
	}
	for _, part := range strings.Split(csv, ",") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) != 2 {
			continue
		}
		dept := strings.TrimSpace(kv[0])
		if !reDeptID.MatchString(dept) {
			continue
		}
		n, err := strconv.Atoi(strings.TrimSpace(kv[1]))
		if err != nil || n <= 0 {
			continue
		}
		out[dept] = n
	}
	return out
}

func laneShare(lane string) int {
	switch lane {
	case "fast":
		return 5
	case "ops":
		return 3
	case "slow":
		return 1
	default:
		return 5
	}
}

// BuildAsynqQueues is the cartesian product of depts × {fast,ops,slow}
// with weight = laneShare * max(DeptWeight, 1).
func BuildAsynqQueues(depts []string, weights map[string]int) map[string]int {
	if weights == nil {
		weights = map[string]int{}
	}
	out := map[string]int{}
	lanes := []string{"fast", "ops", "slow"}
	for _, dept := range depts {
		w := weights[dept]
		if w < 1 {
			w = 1
		}
		for _, lane := range lanes {
			out[LaneDeptQueue(lane, dept)] = laneShare(lane) * w
		}
	}
	return out
}
