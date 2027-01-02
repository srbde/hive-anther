package l2

import "testing"

func TestValidateQuantity(t *testing.T) {
	for _, q := range []string{"1", "10", "1.0", "0.5", "0.00000001", "100.500", "123456789012345678901234567890"} {
		if err := ValidateQuantity(q); err != nil {
			t.Errorf("%q: %v", q, err)
		}
	}
	for _, q := range []string{
		"", " ", " 1", "1 ", "1 000", "1\n", "\t1", "+1", "-1",
		"0x1", "0X1", "0b10", "0o10", "1e0", "1E5", "1.5e-1", "Infinity", "NaN",
		".5", "5.", ".", "1.2.3", "01", "00", "01.5", "1,5", "1_000", "١",
		"0", "0.0", "0.000",
	} {
		if err := ValidateQuantity(q); err == nil {
			t.Errorf("%q accepted", q)
		}
	}
}
