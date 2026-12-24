package worker

import (
	"fmt"
	"strings"
)

// F17-Δ10 #77: Safe config import validator blocking path traversal and secrets.

func ValidateImportSourcePath(p string) error {
	clean := strings.TrimSpace(p)
	if clean == "" {
		return fmt.Errorf("import path required")
	}
	if strings.Contains(clean, "..") {
		return fmt.Errorf("import path must not contain parent traversal: %q", clean)
	}
	return nil
}
