package router

// F21+ #79: Dashboard static preview access guard (bearer or password).

func CanViewDashboardPreview(visibility string, hasBearer, passwordMatched bool) bool {
	if hasBearer || passwordMatched {
		return true
	}
	return visibility == "team" && hasBearer
}
