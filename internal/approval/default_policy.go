package approval

import (
	_ "embed"
	"fmt"
)

//go:embed default_permissions.yaml
var defaultPermissions []byte

// DefaultPolicyConfig is the policy used when no file is configured: read-only
// tools run, everything else asks (arch 10.5).
func DefaultPolicyConfig() *PolicyConfig {
	cfg, err := parsePolicyConfig(defaultPermissions)
	if err != nil {
		panic(fmt.Sprintf("built-in permission policy: %v", err)) // covered by a test
	}
	return cfg
}
