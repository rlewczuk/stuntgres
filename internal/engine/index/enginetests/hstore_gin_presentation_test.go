package enginetests_test

import (
	"bytes"
	"context"
	"slices"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/sqltype"
)

func TestHstoreGinRoutinePresentation(t *testing.T) {
	e := hstoreIndexEngine(t)
	for _, q := range []string{
		"CREATE ROLE hstore_gin_grantee",
		"CREATE TABLE hstore_presentation(h hs_idx.hstore)",
		"INSERT INTO hstore_presentation VALUES ('main=>1')",
		"CREATE INDEX hstore_presentation_gin ON hstore_presentation USING gin(h)",
		"CREATE FUNCTION hstore_present_key(x hs_idx.hstore) RETURNS hs_idx.hstore IMMUTABLE LANGUAGE SQL AS $$SELECT x$$",
		"CREATE INDEX hstore_presentation_expr ON hstore_presentation USING gin((hstore_present_key(h)))",
		"INSERT INTO hstore_presentation VALUES ('pending=>NULL')",
		"CREATE OR REPLACE FUNCTION hstore_present_key(x hs_idx.hstore) RETURNS hs_idx.hstore IMMUTABLE LANGUAGE SQL AS $$SELECT 'changed=>1'::hs_idx.hstore$$",
		"REVOKE EXECUTE ON FUNCTION hs_idx.gin_extract_hstore(hs_idx.hstore,internal) FROM PUBLIC",
	} {
		enginetest.Run(t, e, q)
	}

	plain, plainRoot := ginInstalledRoot(t, e, "hstore_presentation_gin")
	expr, exprRoot := ginInstalledRoot(t, e, "hstore_presentation_expr")
	if !index.ConstructionMatches(plainRoot, plain) || index.ConstructionMatches(exprRoot, expr) || exprRoot.Construction == nil {
		t.Fatal("fixture must contain both clean and indebted construction history")
	}
	if len(plainRoot.Gin.Columns[0].Tokens) == 0 || storage.GinPendingIncidences(plainRoot.Gin) == 0 {
		t.Fatal("fixture must contain main and pending postings")
	}

	oldView := e.CatalogRead()
	oldClass := plain.SQLIndex.Keys[0].Class
	extract := ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: ids.OID(oldClass.Support(2).Routine)}
	exist := ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: ids.OID(oldClass.Search(2).Routine)}
	oldACL := oldView.MustProcedure(extract).ACL
	enginetest.Run(t, e, "GRANT EXECUTE ON FUNCTION hs_idx.gin_extract_hstore(hs_idx.hstore,internal) TO hstore_gin_grantee")
	if authorization.EqualACL(e.CatalogRead().MustProcedure(extract).ACL, oldACL) {
		t.Fatal("GRANT did not change the real callback ACL")
	}
	enginetest.Run(t, e, "DROP OWNED BY hstore_gin_grantee")
	if !authorization.EqualACL(e.CatalogRead().MustProcedure(extract).ACL, oldACL) {
		t.Fatal("DROP OWNED did not remove the real callback grant")
	}
	nextPlain, nextPlainRoot := ginInstalledRoot(t, e, "hstore_presentation_gin")
	nextExpr, nextExprRoot := ginInstalledRoot(t, e, "hstore_presentation_expr")
	compoundSharedPresentation(t, plainRoot, nextPlainRoot)
	compoundSharedPresentation(t, exprRoot, nextExprRoot)
	if !index.ConstructionMatches(nextPlainRoot, nextPlain) || index.ConstructionMatches(nextExprRoot, nextExpr) {
		t.Fatal("ACL transport changed construction status")
	}
	plainRoot, exprRoot = nextPlainRoot, nextExprRoot

	enginetest.Run(t, e, "ALTER FUNCTION hs_idx.gin_extract_hstore(hs_idx.hstore,internal) COST 11")
	enginetest.Run(t, e, "ALTER FUNCTION hs_idx.exist(hs_idx.hstore,text) COST 7")
	current := e.CatalogRead()
	if current.MustProcedure(extract).Cost != 11 || current.MustProcedure(exist).Cost != 7 {
		t.Fatal("planner costs did not publish on the selected routines")
	}
	if _, err := routine.BindClassSupport(current, oldClass); err == nil {
		t.Fatal("detached old class was admitted in the new catalog")
	}
	if bound, err := routine.BindClassSupport(oldView, oldClass); err != nil || bound != oldClass {
		t.Fatal("real retained predecessor lost its capture", err)
	}
	for _, name := range []string{"hstore_presentation_gin", "hstore_presentation_expr"} {
		idx, root := ginInstalledRoot(t, e, name)
		class := idx.SQLIndex.Keys[0].Class
		if class != root.Gin.Columns[0].Binding.Class || class.Support(2).RoutineRevision != uint64(current.MustProcedure(extract).Revision()) ||
			class.Search(2).RoutineRevision != uint64(current.MustProcedure(exist).Revision()) {
			t.Fatal("index/root did not capture both current routine revisions", name)
		}
		if name == "hstore_presentation_gin" {
			compoundSharedPresentation(t, plainRoot, root)
			if !index.ConstructionMatches(root, idx) {
				t.Fatal("cost change invalidated clean construction")
			}
		} else {
			compoundSharedPresentation(t, exprRoot, root)
			if index.ConstructionMatches(root, idx) {
				t.Fatal("cost change erased construction debt")
			}
		}
	}
	enginetest.Run(t, e, "INSERT INTO hstore_presentation VALUES ('after=>2')")
	// An uncommitted routine grant on another session must not block cleanup.
	grantTx := enginetest.StartSession(t, e, nil)
	enginetest.SessionSQL(t, grantTx, "BEGIN")
	enginetest.SessionSQL(t, grantTx, "GRANT EXECUTE ON FUNCTION hs_idx.gin_extract_hstore(hs_idx.hstore,internal) TO hstore_gin_grantee")
	enginetest.Run(t, e, "SELECT gin_clean_pending_list('hstore_presentation_gin')")
	enginetest.SessionSQL(t, grantTx, "ROLLBACK")
	_, cleaned := ginInstalledRoot(t, e, "hstore_presentation_gin")
	if len(cleaned.Entries) != 3 || storage.GinPendingIncidences(cleaned.Gin) != 0 {
		t.Fatal("current hstore root did not admit DML and clean pending postings")
	}
}

func TestHstoreGinTypeGeneration(t *testing.T) {
	ctx := context.Background()
	e := hstoreIndexEngine(t)
	for _, q := range []string{
		"CREATE TABLE hstore_type_gen(id integer, h hs_idx.hstore)",
		"INSERT INTO hstore_type_gen VALUES (1,'a=>NULL,b=>2')",
		"CREATE INDEX hstore_type_gen_gin ON hstore_type_gen USING gin(h)",
		"INSERT INTO hstore_type_gen VALUES (2,'a=>2,b=>NULL')",
	} {
		enginetest.Run(t, e, q)
	}
	s := enginetest.StartSession(t, e, nil)
	rows := enginetest.SessionSQL(t, s, "SELECT h FROM hstore_type_gen").Rows.(*exec.FinalRows)
	reader, err := exec.CaptureSource(ctx, rows.Source.View, rows.Source.Ref)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}

	origIdx, origRoot := ginInstalledRoot(t, e, "hstore_type_gen_gin")
	origType := origRoot.Gin.Columns[0].Binding.Usage.Type
	key := sqltype.GinToken{Tag: 'K', Lexeme: "a"}
	origMain := ginLookup(t, origRoot.Gin.Columns[0], key)
	origPending := ginLookup(t, origRoot.Gin.Pending[0], key)
	if len(origMain) != 1 || len(origPending) != 1 {
		t.Fatal("fixture must contain one main and one pending posting", origMain, origPending)
	}

	step := func(ddl, wantName, wantSQLName, insertSQL string, wantIDs []int64) {
		t.Helper()
		beforeView := e.CatalogRead()
		beforeIdx, beforeRoot := ginInstalledRoot(t, e, "hstore_type_gen_gin")
		beforeClass := beforeIdx.SQLIndex.Keys[0].Class
		beforeMain := ginLookup(t, beforeRoot.Gin.Columns[0], key)
		beforePending := ginLookup(t, beforeRoot.Gin.Pending[0], key)

		enginetest.Run(t, e, ddl)

		afterView := e.CatalogRead()
		afterIdx, afterRoot := ginInstalledRoot(t, e, "hstore_type_gen_gin")
		afterClass := afterIdx.SQLIndex.Keys[0].Class
		afterType, _ := afterClass.HstoreGinTypes()
		if afterType == nil || afterType.Name() != wantName || afterType.SQLName() != wantSQLName ||
			afterRoot.Gin.Columns[0].Binding.Usage.Type != afterType ||
			afterRoot.Gin.Pending[0].Binding.Usage.Type != afterType {
			t.Fatal("GIN index did not adopt successor hstore type generation", ddl, afterType)
		}
		if &ginLookup(t, afterRoot.Gin.Columns[0], key)[0] != &beforeMain[0] ||
			&ginLookup(t, afterRoot.Gin.Pending[0], key)[0] != &beforePending[0] {
			t.Fatal("type generation transition rebuilt GIN posting lists", ddl)
		}
		if _, err := routine.BindClassSupport(afterView, beforeClass); err == nil {
			t.Fatal("detached predecessor class bound in successor catalog", ddl)
		}
		if bound, err := routine.BindClassSupport(beforeView, beforeClass); err != nil || bound != beforeClass {
			t.Fatal("predecessor catalog lost its original class capture", ddl, err)
		}
		enginetest.Run(t, e, insertSQL)
		maintainedIdx, maintainedRoot := ginInstalledRoot(t, e, "hstore_type_gen_gin")
		postings, recheck, err := index.GinHstoreCandidates(ctx, maintainedRoot.Gin, 0, 7, ginInput(t, afterType, "a=>NULL,b=>2"), sqltype.InputEnvironment{})
		if err != nil || !recheck || !slices.Equal(ginPostingID(t, e, maintainedIdx, postings), wantIDs) {
			t.Fatal("wrong candidates after type generation transition", ddl, postings, recheck, err)
		}
		var dump bytes.Buffer
		if err := engine.Dump(ctx, e, &dump); err != nil {
			t.Fatal("dump failed after type generation transition", ddl, err)
		}
	}

	step("ALTER TYPE hs_idx.hstore RENAME TO hs_renamed", "hs_renamed", "hs_idx.hs_renamed",
		"INSERT INTO hstore_type_gen VALUES (3,'a=>NULL,b=>2')", []int64{1, 2, 3})
	enginetest.Run(t, e, "CREATE SCHEMA hs_moved")
	step("ALTER EXTENSION hstore SET SCHEMA hs_moved", "hs_renamed", "hs_moved.hs_renamed",
		"INSERT INTO hstore_type_gen VALUES (4,'a=>NULL,b=>2')", []int64{1, 2, 3, 4})

	read := reader.View.Data()
	for _, p := range append(slices.Clone(origMain), origPending...) {
		row := read.Committed[reader.Ref.Address][p.Position]
		if row.Row != p.Row || row.Version != p.Version || row.Values[1].Type() != origType {
			t.Fatal("retained snapshot lost predecessor row/type authority", row)
		}
	}
	if origRoot.Gin.Columns[0].Binding.Class != origIdx.SQLIndex.Keys[0].Class {
		t.Fatal("type generation transitions mutated original root")
	}
}
