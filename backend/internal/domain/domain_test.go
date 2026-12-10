package domain

import "testing"

func TestValidateAddress(t *testing.T) {
	valid := []string{
		"So11111111111111111111111111111111111111112",
		"EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v",
		"11111111111111111111111111111111", // system program (all zero bytes)
	}
	for _, a := range valid {
		if err := ValidateAddress(a); err != nil {
			t.Errorf("%s should be valid: %v", a, err)
		}
	}
	invalid := []string{"", "abc", "0OIl0OIl0OIl0OIl0OIl0OIl0OIl0OIl", "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1vEPjF"}
	for _, a := range invalid {
		if err := ValidateAddress(a); err == nil {
			t.Errorf("%q should be invalid", a)
		}
	}
}

func TestValidateAmount(t *testing.T) {
	for _, ok := range []string{"1", "1000000", "18446744073709551615"} {
		if err := ValidateAmount(ok); err != nil {
			t.Errorf("%s should be valid", ok)
		}
	}
	for _, bad := range []string{"", "0", "-1", "1.5", "18446744073709551616", "abc"} {
		if err := ValidateAmount(bad); err == nil {
			t.Errorf("%q should be invalid", bad)
		}
	}
}
