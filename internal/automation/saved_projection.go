package automation

// F17-Δ10 #80: Decoupled saved automation schema vs UI projection.

type AutomationProjection struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
	Status  string `json:"status"`
}

func ProjectAutomation(a FactoryAutomation) AutomationProjection {
	name := a.DisplayName
	if name == "" {
		name = a.Name
	}
	return AutomationProjection{ID: a.ID, Name: name, Enabled: a.Enabled, Status: a.LastStatus}
}
