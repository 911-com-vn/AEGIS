package budget

import "fmt"

// F17-Δ9 #17: Credit-gated media gateway check (blocks image/video/TTS spend
// when workspace balance cannot cover the estimated cost).

func CheckMediaCreditGate(balanceTenths, estimatedTenths int) error {
	if estimatedTenths < 0 {
		return fmt.Errorf("invalid media estimate %d", estimatedTenths)
	}
	if balanceTenths < estimatedTenths {
		return fmt.Errorf("insufficient media credits: have %d tenths, need %d tenths", balanceTenths, estimatedTenths)
	}
	return nil
}
