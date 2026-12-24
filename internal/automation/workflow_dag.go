package automation

// F17-Δ19 #294: Workflow DAG cycle checker (OpenBot workflow-graph.ts).
func HasWorkflowCycle(edges map[string][]string) bool {
	const (
		unvisited = 0
		visiting  = 1
		visited   = 2
	)
	state := make(map[string]int, len(edges))
	var dfs func(n string) bool
	dfs = func(n string) bool {
		state[n] = visiting
		for _, next := range edges[n] {
			if state[next] == visiting {
				return true
			}
			if state[next] == unvisited && dfs(next) {
				return true
			}
		}
		state[n] = visited
		return false
	}
	for node := range edges {
		if state[node] == unvisited && dfs(node) {
			return true
		}
	}
	return false
}
