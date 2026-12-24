package cluster

// F17-Δ19 #265: Index repair decision helper (OpenBot index-repair.ts).
type DamagedIndexPlan struct {
	Names       []string
	EstimatedMS int
	TooLarge    bool
}

func PlanIndexRepair(names []string, perIndexMS int, maxTotalMS int) DamagedIndexPlan {
	if perIndexMS <= 0 {
		perIndexMS = 200
	}
	if maxTotalMS <= 0 {
		maxTotalMS = 10_000
	}
	est := len(names) * perIndexMS
	return DamagedIndexPlan{
		Names:       names,
		EstimatedMS: est,
		TooLarge:    est > maxTotalMS,
	}
}

// F17-Δ19 #267: Deterministic event fold/replay helper (thread-replay.ts).
func FoldRunStatusEvents(events []string) string {
	status := "PENDING"
	for _, ev := range events {
		switch ev {
		case "queued":
			status = "QUEUED"
		case "started":
			status = "RUNNING"
		case "completed":
			status = "DONE"
		case "failed":
			status = "ERROR"
		case "cancelled":
			status = "CANCELLED"
		case "orphaned":
			status = "ORPHANED"
		}
	}
	return status
}

// F17-Δ19 #270: Boot integrity check result.
func CheckSchemaVersionRange(current, minRequired int) (bool, string) {
	if current < minRequired {
		return false, "schema version behind minimum required"
	}
	return true, "ok"
}
