package enginetests_test

import (
	"database/sql/driver"
	"reflect"
	"slices"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/parser"
)

func TestLtreeGiSTOptionCapture(t *testing.T) {
	e := engine.New()
	ltreeGiSTInstall(t, e)
	for _, q := range []string{
		"CREATE TABLE ltree_option_keys(id integer,v ltree_root.ltree,w ltree_root.ltree,d tsvector)",
		"CREATE INDEX ltree_option_default ON ltree_option_keys USING gist(v)",
		"CREATE INDEX ltree_option_set ON ltree_option_keys USING gist(v ltree_root.gist_ltree_ops(siglen='4.5'),w ltree_root.gist_ltree_ops(siglen=2024)) INCLUDE(id)",
		"CREATE INDEX ltree_option_vector ON ltree_option_keys USING gist(d)",
		"CREATE INDEX ltree_option_btree ON ltree_option_keys(v)",
	} {
		enginetest.Run(t, e, q)
	}
	view := e.CatalogRead()
	class := ltreeGiSTClass(t, view)
	defaultIdx := gistCopyRelation(t, e, "ltree_option_default")
	explicitIdx := gistCopyRelation(t, e, "ltree_option_set")
	absent, fraction, maximum := defaultIdx.SQLIndex.Keys[0], explicitIdx.SQLIndex.Keys[0], explicitIdx.SQLIndex.Keys[1]
	vector := gistCopyRelation(t, e, "ltree_option_vector").SQLIndex.Keys[0]
	btree := gistCopyRelation(t, e, "ltree_option_btree").SQLIndex.Keys[0]
	assertOption := func(read catalog.Read, key catalog.IndexKey, capture catalog.IndexClassOptions, effective int64) {
		t.Helper()
		if got, ok := index.EffectiveClassSiglen(read, key); !ok || got != effective || key.ClassOptions != capture {
			t.Fatalf("class %s: got capture %+v and effective %d (%t), want %+v and %d", key.Class.Name, key.ClassOptions, got, ok, capture, effective)
		}
	}
	fractional := catalog.IndexClassOptions{Siglen: 4, Text: "4.5", Explicit: true}
	assertOption(view, absent, catalog.IndexClassOptions{}, 8)
	assertOption(view, fraction, fractional, 4)
	assertOption(view, maximum, catalog.IndexClassOptions{Siglen: 2024, Text: "2024", Explicit: true}, 2024)
	assertOption(view, vector, catalog.IndexClassOptions{}, 124)
	if got, ok := index.EffectiveClassSiglen(view, btree); ok || got != 0 {
		t.Fatal("B-tree acquired a GiST option source", got, ok)
	}
	option := func(text string) []parser.ViewOption {
		return []parser.ViewOption{{Name: parser.Identifier{Text: "siglen"}, Value: text, HasValue: true}}
	}
	vectorOne, err := index.BindClassOptions(view, vector.Class, option("1"))
	if err != nil {
		t.Fatal("ltree alignment rule changed incumbent tsvector options", err)
	}
	vector.ClassOptions = vectorOne
	assertOption(view, vector, catalog.IndexClassOptions{Siglen: 1, Text: "1", Explicit: true}, 1)

	attrs := enginetest.Tuples(enginetest.Run(t, e, `
SELECT c.relname, a.attnum, a.attoptions::text
FROM pg_class c JOIN pg_attribute a ON a.attrelid=c.oid
WHERE c.relname IN ('ltree_option_default','ltree_option_set','ltree_option_vector') AND a.attnum>0
ORDER BY c.relname,a.attnum`))
	wantAttrs := [][]driver.Value{
		{"ltree_option_default", int64(1), nil},
		{"ltree_option_set", int64(1), "{siglen=4.5}"},
		{"ltree_option_set", int64(2), "{siglen=2024}"},
		{"ltree_option_set", int64(3), nil},
		{"ltree_option_vector", int64(1), nil},
	}
	if !reflect.DeepEqual(attrs, wantAttrs) {
		t.Fatalf("attoptions = %v, want %v", attrs, wantAttrs)
	}
	assertPresentation := func(className string) {
		t.Helper()
		rows := enginetest.Tuples(enginetest.Run(t, e, `
SELECT pg_get_indexdef('ltree_option_default'::regclass), pg_get_indexdef('ltree_option_set'::regclass),
       pg_get_indexdef('ltree_option_set'::regclass,1,true)`))
		want := [][]driver.Value{{
			"CREATE INDEX ltree_option_default ON public.ltree_option_keys USING gist (v)",
			"CREATE INDEX ltree_option_set ON public.ltree_option_keys USING gist (v ltree_root." + className +
				" (siglen='4.5'), w ltree_root." + className + " (siglen='2024')) INCLUDE (id)",
			"v",
		}}
		if !reflect.DeepEqual(rows, want) {
			t.Fatalf("pg_get_indexdef = %v, want %v", rows, want)
		}
	}
	assertPresentation("gist_ltree_ops")
	if err := index.ValidateIndexDefinition(view, explicitIdx); err != nil {
		t.Fatal("authentic captured index did not pass definition validation", err)
	}
	// Exercise restore definition validation independently of
	// SQL's option parser: neither lexical nor effective data can stand alone.
	for _, tc := range []struct {
		name    string
		capture catalog.IndexClassOptions
	}{
		{"inconsistent rounded value", catalog.IndexClassOptions{Siglen: 8, Text: "4.5", Explicit: true}},
		{"unparseable text", catalog.IndexClassOptions{Siglen: 4, Text: "invalid", Explicit: true}},
		{"nonzero absent capture", catalog.IndexClassOptions{Siglen: 8}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad, definition := *explicitIdx, *explicitIdx.SQLIndex
			definition.Keys = slices.Clone(definition.Keys)
			definition.Keys[0].ClassOptions = tc.capture
			bad.SQLIndex = &definition
			if err := index.ValidateIndexDefinition(view, &bad); err == nil {
				t.Fatal("definition validation admitted malformed stored options", tc.capture)
			}
		})
	}

	slot, present := view.FamilySupport(class.Family, class.InputType, class.InputType, 10)
	if !present {
		t.Fatal("installed slot 10 is missing")
	}
	proc := view.MustProcedure(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: slot.Function})
	broken := catalog.CloneState(view.State())
	malformed := *proc
	malformed.Result = 2281 // internal, not the released void result.
	broken.SetDescriptor(proc.Address(), &malformed)
	assertUnavailable := func(read catalog.Read) {
		t.Helper()
		for _, key := range []catalog.IndexKey{absent, fraction} {
			if size, ok := index.EffectiveClassSiglen(read, key); ok || size != 0 {
				t.Fatal("unavailable slot 10 still granted options", key, size, ok)
			}
		}
		if _, err := index.BindClassOptions(read, fraction.Class, option("8")); err == nil {
			t.Fatal("unavailable slot 10 still accepted explicit options")
		}
		if err := index.ValidateIndexDefinition(read, explicitIdx); err == nil {
			t.Fatal("unavailable slot 10 still validated a captured explicit definition")
		}
	}
	assertUnavailable(view.WithState(broken))

	// Mutable routine parallel annotations must not break hard support or option authority.
	enginetest.Run(t, e, "ALTER FUNCTION ltree_root.ltree_consistent(internal, ltree_root.ltree, smallint, oid, internal) PARALLEL RESTRICTED")
	enginetest.Run(t, e, "ALTER FUNCTION ltree_root.ltree_gist_options(internal) PARALLEL RESTRICTED")
	restricted := e.CatalogRead()
	assertOption(restricted, absent, catalog.IndexClassOptions{}, 8)
	assertOption(restricted, fraction, fractional, 4)
	enginetest.Run(t, e, "CREATE INDEX ltree_option_restricted ON ltree_option_keys USING gist(v ltree_root.gist_ltree_ops(siglen=8))")
	enginetest.Run(t, e, "INSERT INTO ltree_option_keys VALUES (1, 'Top.A', 'Top.B', NULL)")

	// A real rename must not invalidate the sealed option source. A real DROP
	// of the loose support row must invalidate new options only in the current
	// view while keeping already-captured explicit index definitions writable.
	enginetest.Run(t, e, "ALTER OPERATOR CLASS ltree_root.gist_ltree_ops USING gist RENAME TO renamed_ltree_gist")
	renamed := e.CatalogRead()
	renameClass, present := renamed.OperatorClass(class.Address().ObjectID)
	if !present || renameClass.Origin != class.Origin || renameClass.Name() != "renamed_ltree_gist" {
		t.Fatal("fixture did not publish a rename of the exact installed class", renameClass)
	}
	assertPresentation("renamed_ltree_gist")
	assertOption(renamed, absent, catalog.IndexClassOptions{}, 8)
	assertOption(renamed, fraction, fractional, 4)
	enginetest.Run(t, e, "ALTER OPERATOR FAMILY ltree_root.gist_ltree_ops USING gist DROP FUNCTION 10(ltree_root.ltree,ltree_root.ltree)")
	current := e.CatalogRead()
	if _, exists := current.FamilySupport(class.Family, class.InputType, class.InputType, 10); exists || current.Get(proc.Address()) == nil {
		t.Fatal("fixture did not remove just the actual loose callback row")
	}
	assertUnavailable(current)
	enginetest.Run(t, e, "DROP INDEX ltree_option_set, ltree_option_restricted")
	enginetest.Run(t, e, "INSERT INTO ltree_option_keys VALUES (2, 'Top.C', 'Top.D', NULL)")
	assertOption(current, vector, catalog.IndexClassOptions{Siglen: 1, Text: "1", Explicit: true}, 1)
	if view.Get(class.Address()) != class || view.Get(slot.Address()) != slot || view.Get(proc.Address()) != proc ||
		explicitIdx.SQLIndex.Keys[0] != fraction {
		t.Fatal("catalog changes mutated the retained option/class capture")
	}
	assertOption(view, absent, catalog.IndexClassOptions{}, 8)
	assertOption(view, fraction, fractional, 4)
	assertOption(renamed, fraction, fractional, 4)
	enginetest.LockEmpty(t, e)
}
