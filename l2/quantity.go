package l2

import (
	"fmt"
	"regexp"
	"strings"
)

var plainDecimal = regexp.MustCompile(`^(0|[1-9][0-9]*)(\.[0-9]+)?$`)

// ValidateQuantity checks that q is a token quantity every contract reads the same way:
// an unsigned decimal above zero, such as "5", "1.0" or "0.001". Signs, spaces, exponents,
// other bases, ".5", "5." and "01" are refused. It does not know the token's precision.
//
// The chain does not refuse all of these everywhere: some actions still read "0x10" as 16.
// The tokens contract's transfer also takes "01", but its issue does not.
func ValidateQuantity(q string) error {
	if !plainDecimal.MatchString(q) {
		return fmt.Errorf("l2: quantity %q is not a plain decimal", q)
	}
	if strings.Trim(q, "0.") == "" {
		return fmt.Errorf("l2: quantity %q is not above zero", q)
	}
	return nil
}
