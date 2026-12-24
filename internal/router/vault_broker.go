package router

import "fmt"

// F21+ #60: Approval-gated external password-manager secret request contract.

func CheckVaultSecretRequest(approvalGranted bool, secretRef string) error {
	if secretRef == "" {
		return fmt.Errorf("secret reference required")
	}
	if !approvalGranted {
		return fmt.Errorf("vault secret %q denied: explicit approval grant required", secretRef)
	}
	return nil
}
