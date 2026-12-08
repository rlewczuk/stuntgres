package reference_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"stuntgres/reference/fixture"
)

// PostgreSQL stores exactly the corpus payloads. The native session accepts the
// same definitions and publishes one tree for each of them.
func TestReferenceNodeTreeExactRepresentationCorpus(t *testing.T) {
	for _, corpus := range fixture.NodeTreeCorpora(t) {
		t.Run(corpus.Name, func(t *testing.T) {
			p := fixture.NewScenario(t)
			for _, b := range p.Backends() {
				t.Run(b.Name, func(t *testing.T) { nodeTreeCorpusCheck(t, p, b, corpus) })
			}
		})
	}
}

func nodeTreeCorpusCheck(t *testing.T, p *fixture.Pair, b fixture.Backend, corpus fixture.NodeTreeCorpus) {
	ctx := context.WithValue(p.Ctx, fixture.RecorderKey{}, b.Recorder)
	// A corpus may install its extensions in a schema of their own.
	defer func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if _, err := b.DB.ExecContext(ctx, "DROP SCHEMA IF EXISTS ext CASCADE"); err != nil {
			t.Error(err)
		}
	}()
	for _, statement := range corpus.Statements {
		if _, err := b.DB.ExecContext(ctx, statement); err != nil {
			t.Fatal(statement, err)
		}
	}
	read := func(query string, visit func(string, any)) {
		t.Helper()
		rows, err := b.DB.QueryContext(ctx, query)
		if err != nil {
			t.Fatal(query, err)
		}
		defer rows.Close()
		for rows.Next() {
			var key string
			var value any
			if err := rows.Scan(&key, &value); err != nil {
				t.Fatal(err)
			}
			visit(key, fixture.Normalize(value))
		}
		if err := rows.Err(); err != nil {
			t.Fatal(query, err)
		}
	}
	names := map[string]string{}
	for _, query := range fixture.NodeTreeCorpusNames {
		read(query, func(oid string, label any) { names[oid] = label.(string) })
	}
	seen := map[string]bool{}
	for _, query := range fixture.NodeTreeCorpusTrees {
		read(query, func(key string, value any) {
			tree := value.(string)
			want, ok := corpus.Want[key]
			if !ok {
				if !strings.HasPrefix(key, "rule.qual ") || tree != "<>" {
					t.Errorf("%s: unexpected tree %s", key, tree)
				}
				return
			}
			seen[key] = true
			if tree == "" {
				t.Errorf("%s: empty tree", key)
			}
			if got := fixture.NodeTreeCorpusPayload(tree, names); b.PG && got != want {
				t.Errorf("%s\n got %s\nwant %s", key, got, want)
			}
		})
	}
	if len(seen) != len(corpus.Want) {
		t.Errorf("read %d of %d trees", len(seen), len(corpus.Want))
	}
}
