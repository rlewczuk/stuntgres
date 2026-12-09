package enginetests_test

import (
	"bytes"
	"strings"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/sqltype"
)

func TestPgTrgmIndexTypeReplay(t *testing.T) {
	source, target := engine.New(), engine.New()
	for _, command := range []string{
		"CREATE SCHEMA trigram_replay",
		"CREATE EXTENSION pg_trgm",
		"CREATE TABLE opaque_keys (k gtrgm)",
		"INSERT INTO opaque_keys VALUES (NULL)",
		"ALTER EXTENSION pg_trgm SET SCHEMA trigram_replay",
	} {
		enginetest.Run(t, source, command)
	}
	// Separate actual allocator domain and stage coordinates.
	target.Mu.Lock()
	for range 8 {
		if _, err := target.Catalog.AllocateOIDLocked(); err != nil {
			target.Mu.Unlock()
			t.Fatal(err)
		}
	}
	target.Mu.Unlock()
	before, oldExt, oldGin, oldGist := pgTrgmIndexCatalog(t, source)
	oldBase := before.MustType(oldExt.Installation.Members[26])
	oldArray := before.MustType(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(oldBase.Array)})
	var script bytes.Buffer
	if err := engine.Dump(t.Context(), source, &script); err != nil {
		t.Fatal(err)
	}
	for line := range strings.SplitSeq(script.String(), "\n") {
		if !strings.Contains(line, "gtrgm") && !strings.Contains(line, "trgm_ops") {
			continue
		}
		for _, prefix := range []string{"CREATE TYPE ", "CREATE FUNCTION ", "CREATE OPERATOR CLASS ", "CREATE OPERATOR FAMILY "} {
			if strings.HasPrefix(line, prefix) {
				t.Fatal("released declarations must come from CREATE EXTENSION, not duplicate SQL", line)
			}
		}
		if strings.HasPrefix(line, "ALTER OPERATOR FAMILY ") && strings.Contains(line, " ADD ") {
			t.Fatal("released family members must come from CREATE EXTENSION, not duplicate SQL", line)
		}
	}
	if err := engine.Restore(t.Context(), target, bytes.NewReader(script.Bytes())); err != nil {
		t.Fatal(err)
	}
	after, ext, gin, gist := pgTrgmIndexCatalog(t, target)
	base := after.MustType(ext.Installation.Members[26])
	array := after.MustType(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(base.Array)})
	if ext.Installation == oldExt.Installation || base.Address() == oldBase.Address() || base.SQLType == oldBase.SQLType ||
		array.Address() == oldArray.Address() || array.SQLType == oldArray.SQLType || array.SQLType.Element() != base.SQLType ||
		gist.StorageType != base.Address().ObjectID || gist.StorageType == oldGist.StorageType || gin.Family == oldGin.Family || gist.Family == oldGist.Family {
		t.Fatal("symbolic replay reused a source type, family or recipe generation")
	}
	for _, class := range []*catalog.OperatorClass{gin, gist} {
		if class.Origin.Installation != ext.Installation {
			t.Fatal("class does not belong to the actual destination recipe")
		}
		if _, err := extension.PgTrgmClassBindings(after, class); err != nil {
			t.Fatal("restored authentic binding failed", err)
		}
	}
	if _, err := catalog.CaptureTypeIO(after, oldBase.SQLType, sqltype.TypeIOInput); err == nil {
		t.Fatal("source type admitted to destination callback authority")
	}
	in, out, installed, err := catalog.InstalledTypeIO(after, base)
	if err != nil || !installed || in.Origin.Installation != ext.Installation || out.Origin.Installation != ext.Installation {
		t.Fatal("destination actual I/O generation not installed", err)
	}
	fact, err := pgcatalog.TypeFacts(t.Context(), after, base, sqltype.OutputEnvironment{})
	if err != nil || fact.Kind != "b" || fact.Category != "U" || fact.Length != -1 || fact.ByValue || fact.Alignment != "i" || fact.Storage != "p" ||
		fact.Input != uint32(in.Address().ObjectID) || fact.Output != uint32(out.Address().ObjectID) {
		t.Fatal("wrong gtrgm catalog facts", fact, err)
	}
	fact, err = pgcatalog.TypeFacts(t.Context(), after, array, sqltype.OutputEnvironment{})
	if err != nil || fact.Kind != "b" || fact.Category != "A" || fact.Length != -1 || fact.ByValue || fact.Alignment != "i" || fact.Storage != "x" ||
		fact.Input != 750 || fact.Output != 751 || fact.Element != base.SQLType.ID() {
		t.Fatal("wrong generated array facts", fact, err)
	}
	public := ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: ids.PublicNamespaceOID}
	a := after.NameAddress(ids.NameKey{ClassID: ids.RelationClassID, Namespace: public, Name: "opaque_keys"})
	relation, ok := after.Relation(a)
	if !ok || len(relation.Columns) != 1 || relation.Columns[0].Usage.Type != base.SQLType {
		t.Fatal("ordinary NULL-only column retained a foreign descriptor")
	}
	if _, err := extension.PgTrgmClassBindings(before, oldGist); err != nil {
		t.Fatal("replay mutated the retained source installation", err)
	}
}

func TestPgTrgmIndexFamilyMutationReplay(t *testing.T) {
	source, target := engine.New(), engine.New()
	for _, command := range []string{
		"CREATE EXTENSION pg_trgm",
		"CREATE TABLE docs (id integer, s text)",
		"INSERT INTO docs VALUES (1, 'c_t'), (2, 'cat')",
		"CREATE INDEX trgm_gist ON docs USING gist (s gist_trgm_ops)",
		"ALTER OPERATOR FAMILY gist_trgm_ops USING gist DROP OPERATOR 3 (text,text)",
		"ALTER OPERATOR FAMILY gist_trgm_ops USING gist DROP OPERATOR 4 (text,text)",
		"ALTER OPERATOR FAMILY gist_trgm_ops USING gist ADD OPERATOR 4 pg_catalog.~~*(text,text)",
		"ALTER OPERATOR FAMILY gist_trgm_ops USING gist ADD OPERATOR 12 pg_catalog.=(integer,integer)",
		"INSERT INTO docs VALUES (3, 'c_t')",
	} {
		enginetest.Run(t, source, command)
	}
	target.Mu.Lock()
	for range 8 {
		if _, err := target.Catalog.AllocateOIDLocked(); err != nil {
			target.Mu.Unlock()
			t.Fatal(err)
		}
	}
	target.Mu.Unlock()
	var script bytes.Buffer
	if err := engine.Dump(t.Context(), source, &script); err != nil {
		t.Fatal(err)
	}
	if err := engine.Restore(t.Context(), target, bytes.NewReader(script.Bytes())); err != nil {
		t.Fatal(err)
	}
	after, ext, _, gist := pgTrgmIndexCatalog(t, target)
	if len(ext.Installation.FamilyMembers) != 33 {
		t.Fatalf("restored installation lost sealed family rows: got %d", len(ext.Installation.FamilyMembers))
	}
	if _, ok := after.FamilyOperator(gist.Family, 25, 25, 3, 's'); ok {
		t.Fatal("dropped loose strategy 3 reappeared after restore")
	}
	if row, ok := after.FamilyOperator(gist.Family, 25, 25, 4, 's'); !ok || row.Operator != 1627 {
		t.Fatal("user-replaced strategy 4 was not preserved after restore")
	}
	if row, ok := after.FamilyOperator(gist.Family, 23, 23, 12, 's'); !ok || row.Operator != 96 {
		t.Fatal("user-added strategy 12 was not preserved after restore")
	}
	bindings, err := extension.PgTrgmClassBindings(after, gist)
	if err != nil {
		t.Fatal("altered GiST family failed class binding after restore:", err)
	}
	if bindings.Strategies[3] != nil || bindings.Strategies[4] != nil || bindings.Strategies[1] == nil {
		t.Fatalf("dropped/replaced strategies must not authenticate while authentic siblings survive: %+v", bindings.Strategies)
	}
	s := enginetest.StartSession(t, target, nil)
	enginetest.SessionSQL(t, s, "INSERT INTO docs VALUES (4, 'c_t')")
	enginetest.SessionSQL(t, s, "SET enable_seqscan = off")
	explain := func(q string) string {
		rows := enginetest.Tuples(enginetest.SessionSQL(t, s, "EXPLAIN "+q))
		var b strings.Builder
		for _, row := range rows {
			if len(row) > 0 {
				if line, ok := row[0].(string); ok {
					b.WriteString(line)
					b.WriteByte('\n')
				}
			}
		}
		return b.String()
	}
	if plan := explain(`SELECT id FROM docs WHERE s LIKE 'c\_t' ORDER BY id`); strings.Contains(plan, "trgm_gist") {
		t.Fatalf("dropped strategy 3 still accelerated:\n%s", plan)
	}
	if plan := explain(`SELECT id FROM docs WHERE s ILIKE 'c\_t' ORDER BY id`); strings.Contains(plan, "trgm_gist") {
		t.Fatalf("user-replaced strategy 4 must not authenticate for acceleration:\n%s", plan)
	}
	if plan := explain(`SELECT id FROM docs WHERE s % 'cat' ORDER BY id`); !strings.Contains(plan, "trgm_gist") {
		t.Fatalf("authentic strategy 1 lost acceleration after restore:\n%s", plan)
	}
}
