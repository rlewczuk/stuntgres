package authorization

import (
	"context"
	"fmt"
	"strings"
)

// CheckRolePassword runs the stock C-locale hook before empty clearing or
// encryption. No catalog, session or settings lock may be held by its caller.
func CheckRolePassword(ctx context.Context, name, password string, minimum int32) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	verifier := parseRolePasswordVerifier(password)
	if verifier.Method() != "" {
		matches, err := verifier.VerifyPlaintext(ctx, name, name)
		if err != nil {
			return err
		}
		if matches {
			return roleDiagnostic("22023", "password must not equal user name", "")
		}
		return nil
	}
	if int64(len(password)) < int64(minimum) {
		return roleDiagnostic("22023", "password is too short", fmt.Sprintf(`password must be at least "passwordcheck.min_password_length" (%d) bytes long`, minimum))
	}
	if strings.Contains(password, name) {
		return roleDiagnostic("22023", "password must not contain user name", "")
	}
	letter, other := false, false
	for i := range len(password) {
		c := password[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' {
			letter = true
		} else {
			other = true
		}
	}
	if !letter || !other {
		return roleDiagnostic("22023", "password must contain both letters and nonletters", "")
	}
	return nil
}
