package reference_test

import (
	"os"
	"stuntgres/reference/fixture"
	"testing"
)

func TestMain(m *testing.M) {
	os.Exit(fixture.Main(m, fixture.WithLegacyCryptoProvider(), fixture.WithAlterSystemDisabled(), fixture.WithPasswordCheck(), fixture.WithPgPrewarmAutoprewarm(1, false)))
}
