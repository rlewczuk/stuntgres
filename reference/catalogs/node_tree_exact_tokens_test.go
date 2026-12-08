package reference_test

import (
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceNodeTreeExactRepresentationTokens(t *testing.T) {
	// outToken escaping is not SQL quoting and counts UTF8 bytes, not runes.
	// SQL cannot create a zero-length identifier; nil/empty token owner units
	// therefore use fixture data rather than inventing SQL input authority.
	for _, tc := range []struct{ name, encoded string }{
		{"é", "é"}, {"1 x", `\1\ x`}, {"<x", `\<x`}, {"-1", `\-1`}, {"+.1", `\+.1`}, {"a(b){c}", `a\(b\)\{c\}`}, {`a\b`, `a\\b`}, {"a\tb", "a\\\tb"}, {"a\nb", "a\\\nb"}, {`"x`, `\"x`},
	} {
		t.Run(tc.encoded, func(t *testing.T) {
			p := fixture.NewScenario(t)
			for _, b := range p.Backends() {
				t.Run(b.Name, func(t *testing.T) {
					quoted := `"` + strings.ReplaceAll(tc.name, `"`, `""`) + `"`
					nodeTreeExec(t, p, b, "CREATE VIEW nte_token AS SELECT 1 AS "+quoted)
					payload := strings.Replace(fixture.NodeTreeSelect(fixture.NodeTreeIntOne), ":resname ?column?", ":resname "+tc.encoded, 1)
					fixture.NodeTreeRoutes(t, p, b, "SELECT ev_action FROM pg_rewrite WHERE ev_class='nte_token'::regclass", "("+payload+")", nil, "")
				})
			}
		})
	}
}
