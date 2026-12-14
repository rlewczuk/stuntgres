package core_test

import (
	"bytes"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/sqltype"
)

func corpusRows(t *testing.T, s *session.Session, query string, visit func(key string, value sqltype.Value)) {
	t.Helper()
	rows := enginetest.SessionSQL(t, s, query).Rows
	for {
		var row [2]sqltype.Value
		ok, err := rows.Next(t.Context(), row[:])
		if err != nil {
			t.Fatal(query, err)
		}
		if !ok {
			return
		}
		key, err := row[0].Text()
		if err != nil {
			t.Fatal(query, err)
		}
		visit(key, row[1])
	}
}

// corpusPayloads reads every tree of the corpus, its identities labeled.
func corpusPayloads(t *testing.T, s *session.Session) map[string]string {
	t.Helper()
	names := map[string]string{}
	for _, query := range nodeTreeCorpusNames {
		corpusRows(t, s, query, func(key string, value sqltype.Value) {
			label, err := value.Text()
			if err != nil {
				t.Fatal(query, err)
			}
			names[key] = label
		})
	}
	payloads := map[string]string{}
	for _, query := range nodeTreeCorpusTrees {
		corpusRows(t, s, query, func(key string, value sqltype.Value) {
			payload, err := value.ExactNodeTree().AppendPayload(t.Context(), nil)
			if err != nil {
				t.Fatal(key, err)
			}
			got := nodeTreeCorpusPayload(string(payload), names)
			if previous, ok := payloads[key]; ok && previous != got {
				t.Errorf("%s: two payloads\n%s\n%s", key, previous, got)
			}
			payloads[key] = got
		})
	}
	return payloads
}

// Every stored definition of the corpus must carry the payload PostgreSQL
// stores for it.
func TestNodeTreeExactRepresentationCorpus(t *testing.T) {
	coreParallel(t)
	for _, corpus := range nodeTreeCorpora(t) {
		t.Run(corpus.Name, func(t *testing.T) {
			s := enginetest.StartSession(t, engine.New(), nil)
			for _, statement := range corpus.Statements {
				enginetest.SessionSQL(t, s, statement)
			}
			payloads := corpusPayloads(t, s)
			for key, got := range payloads {
				want, ok := corpus.Want[key]
				if !ok && (!strings.HasPrefix(key, "rule.qual ") || got != "<>") {
					t.Errorf("%s: unexpected tree %s", key, got)
				}
				if ok && got != want {
					t.Errorf("%s\n got %s\nwant %s", key, got, want)
				}
			}
			for key := range corpus.Want {
				if _, ok := payloads[key]; !ok {
					t.Errorf("%s: missing tree", key)
				}
			}
		})
	}
}

// These definitions have no Dump/Restore form: the script is rejected for
// reasons that do not concern their trees.
var corpusNotReplayed = []string{"CREATE VIEW e251 ", "CREATE RULE r8 ", "CREATE FUNCTION f10(", "CREATE TABLE rgu("}

// Dump writes these expressions in an equivalent SQL form that analysis stores
// differently: XML literals, IN lists, implicit casts and row constructors.
var corpusReplayedOtherwise = map[string]bool{
	"attrdef acl.3": true, "attrdef at1.2": true, "attrdef at1.9": true, "attrdef bin.11": true,
	"attrdef d2.17": true, "attrdef d2.30": true, "attrdef d2.34": true,
	"attrdef lk.17": true, "attrdef lk.30": true, "attrdef lk.34": true,
	"con ck2": true, "con ck5": true,
}

// A restored definition owns its destination's identities. Replaying one script
// into catalogs whose object identities differ gives equal labeled payloads, and
// no payload keeps an identity its own catalog does not have.
func TestNodeTreeExactRepresentationCorpusRestore(t *testing.T) {
	coreParallel(t)
	constraintDeps := regexp.MustCompile(`:constraintDeps \(o[^)]*\)`)
	dependencies := func(payload string) []string {
		return constraintDeps.FindAllString(payload, -1)
	}
	skipped := map[string]bool{}
	unlabeled := regexp.MustCompile(`:(?:relid|resorigtbl|consttype|vartype|funcid|opno|opfuncid|constraint|checkAsUser|seqid|resulttype|paramtype|aggfnoid|winfnoid) (\d{5,}) `)
	for _, corpus := range nodeTreeCorpora(t) {
		t.Run(corpus.Name, func(t *testing.T) {
			source := engine.New()
			s := enginetest.StartSession(t, source, nil)
			for _, statement := range corpus.Statements {
				if i := slices.IndexFunc(corpusNotReplayed, func(prefix string) bool { return strings.HasPrefix(statement, prefix) }); i >= 0 {
					skipped[corpusNotReplayed[i]] = true
					continue
				}
				enginetest.SessionSQL(t, s, statement)
			}
			original := corpusPayloads(t, s)
			var script bytes.Buffer
			if err := engine.Dump(t.Context(), source, &script); err != nil {
				t.Fatal(err)
			}
			restore := func(e *core.Engine, objects int) map[string]string {
				t.Helper()
				for i := range objects {
					enginetest.Run(t, e, fmt.Sprintf("CREATE TABLE shift%d(v integer)", i))
				}
				if err := engine.Restore(t.Context(), e, bytes.NewReader(script.Bytes())); err != nil {
					t.Fatal(err)
				}
				return corpusPayloads(t, enginetest.StartSession(t, e, nil))
			}
			first, second := restore(engine.New(), 3), restore(engine.New(), 40)
			for key := range original {
				if got, ok := first[key]; !ok {
					t.Errorf("%s: missing restored tree", key)
				} else if rewritten := strings.HasPrefix(key, "rule.") || strings.HasPrefix(key, "body "); rewritten {
					// Dump writes queries with its own aliases and join forms.
					if got, want := dependencies(got), dependencies(original[key]); !slices.Equal(got, want) {
						t.Errorf("%s: restored constraint dependencies %q, want %q", key, got, want)
					}
				} else if changed := corpusReplayedOtherwise[key]; (got != original[key]) != changed {
					t.Errorf("%s: restored payload\n%s\noriginal\n%s", key, got, original[key])
				}
			}
			for key, got := range first {
				if got != second[key] {
					t.Errorf("%s: payload depends on the destination\n%s\n%s", key, got, second[key])
				}
				for _, match := range unlabeled.FindAllStringSubmatch(got, -1) {
					if len(match[1]) > 5 || match[1] >= "16384" {
						t.Errorf("%s: foreign identity %s", key, match[0])
					}
				}
			}
		})
	}
	if len(skipped) != len(corpusNotReplayed) {
		t.Errorf("stale unreplayed definitions: %v of %v", skipped, corpusNotReplayed)
	}
}
