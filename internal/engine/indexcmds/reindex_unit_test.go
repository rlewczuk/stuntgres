package indexcmds_test

import (
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/ids"
)

func TestReindexOrdinaryRoots(t *testing.T) {
	e := engine.New()
	for _, q := range []string{
		"CREATE TABLE t(n INT, s TEXT)",
		"INSERT INTO t VALUES (2,'b'),(1,'a'),(2,'B'),(NULL,NULL),(3,'c')",
		"CREATE INDEX ix1 ON t(n)",
		"CREATE INDEX ix2 ON t(lower(s))",
		"CREATE MATERIALIZED VIEW mv AS SELECT n FROM t",
		"CREATE INDEX mv_ix ON mv(n)",
	} {
		enginetest.Run(t, e, q)
	}
	d1, r1 := btreeRoot(t, e, "ix1")
	d2, r2 := btreeRoot(t, e, "ix2")
	dmv, rmv := btreeRoot(t, e, "mv_ix")

	enginetest.Run(t, e, "REINDEX (verbose false, concurrently false) INDEX ix1")
	d1After, r1After := btreeRoot(t, e, "ix1")
	if d1After.Address() != d1.Address() || d1After.StorageLocator == d1.StorageLocator || r1After == r1 {
		t.Fatal("REINDEX INDEX did not allocate fresh storage locator and root")
	}
	if e.Storage.IndexRoots[d2.Address()] != r2 || e.Storage.IndexRoots[dmv.Address()] != rmv {
		t.Fatal("REINDEX INDEX touched sibling or matview root")
	}

	enginetest.Run(t, e, "REINDEX TABLE mv")
	dmvAfter, rmvAfter := btreeRoot(t, e, "mv_ix")
	if dmvAfter.Address() != dmv.Address() || dmvAfter.StorageLocator == dmv.StorageLocator || rmvAfter == rmv {
		t.Fatal("REINDEX TABLE on materialized view did not replace root")
	}
	enginetest.LockEmpty(t, e)
}

func TestReindexTransactionRoots(t *testing.T) {
	e := engine.New()
	s := enginetest.StartSession(t, e, nil)
	for _, q := range []string{
		"CREATE TABLE tx_t(n INT)",
		"INSERT INTO tx_t VALUES (1),(2)",
		"CREATE INDEX tx_ix ON tx_t(n)",
	} {
		enginetest.SessionSQL(t, s, q)
	}
	d0, r0 := btreeRoot(t, e, "tx_ix")

	// Rollback retains predecessor descriptor and root.
	enginetest.SessionSQL(t, s, "BEGIN")
	enginetest.SessionSQL(t, s, "INSERT INTO tx_t VALUES (3)")
	enginetest.SessionSQL(t, s, "REINDEX INDEX tx_ix")
	enginetest.SessionSQL(t, s, "ROLLBACK")
	dAfterRB, rAfterRB := btreeRoot(t, e, "tx_ix")
	if dAfterRB != d0 || rAfterRB != r0 {
		t.Fatal("rolled back REINDEX mutated committed descriptor or root")
	}

	// Commit publishes fresh locator/root including own writes.
	enginetest.SessionSQL(t, s, "BEGIN")
	enginetest.SessionSQL(t, s, "INSERT INTO tx_t VALUES (3)")
	enginetest.SessionSQL(t, s, "REINDEX INDEX tx_ix")
	enginetest.SessionSQL(t, s, "REINDEX TABLE tx_t")
	enginetest.SessionSQL(t, s, "COMMIT")
	dAfterCommit, rAfterCommit := btreeRoot(t, e, "tx_ix")
	if dAfterCommit.Address() != d0.Address() || dAfterCommit.StorageLocator == d0.StorageLocator || rAfterCommit == r0 || len(rAfterCommit.Entries) != 3 {
		t.Fatalf("committed REINDEX did not publish fresh root with own writes: entries=%d", len(rAfterCommit.Entries))
	}
	enginetest.LockEmpty(t, e)
}

func TestReindexGlobalSelection(t *testing.T) {
	e := engine.New()
	for _, q := range []string{
		"CREATE SCHEMA s1",
		"CREATE SCHEMA s2",
		"CREATE TABLE s1.t1(n INT)",
		"CREATE INDEX ix1 ON s1.t1(n)",
		"CREATE TABLE s2.t2(n INT)",
		"CREATE INDEX ix2 ON s2.t2(n)",
	} {
		enginetest.Run(t, e, q)
	}
	getRoot := func(schema, name string) (ids.ObjectAddress, any) {
		ns := e.CatalogRead().NameAddress(ids.NameKey{ClassID: ids.NamespaceClassID, Name: schema})
		addr := e.CatalogRead().NameAddress(ids.NameKey{ClassID: ids.RelationClassID, Namespace: ns, Name: name})
		e.Mu.Lock()
		defer e.Mu.Unlock()
		return addr, e.Storage.IndexRoots[addr]
	}
	a1, r1Before := getRoot("s1", "ix1")
	a2, r2Before := getRoot("s2", "ix2")

	// REINDEX SCHEMA s1 rebuilds only s1.ix1.
	enginetest.Run(t, e, "REINDEX SCHEMA s1")
	_, r1AfterSchema := getRoot("s1", "ix1")
	_, r2AfterSchema := getRoot("s2", "ix2")
	if r1AfterSchema == r1Before {
		t.Fatal("REINDEX SCHEMA s1 did not rebuild s1.ix1")
	}
	if r2AfterSchema != r2Before {
		t.Fatal("REINDEX SCHEMA s1 touched s2.ix2")
	}

	// REINDEX DATABASE rebuilds both user schemas.
	enginetest.Run(t, e, "REINDEX DATABASE")
	_, r1AfterDB := getRoot("s1", "ix1")
	_, r2AfterDB := getRoot("s2", "ix2")
	if r1AfterDB == r1AfterSchema || r2AfterDB == r2AfterSchema {
		t.Fatalf("REINDEX DATABASE did not rebuild both schemas: a1=%v a2=%v", a1, a2)
	}
	enginetest.LockEmpty(t, e)
}

func TestReindexConcurrentSwap(t *testing.T) {
	e := engine.New()
	for _, q := range []string{
		"CREATE TABLE p(id INT CONSTRAINT p_pk PRIMARY KEY, k INT CONSTRAINT p_uk UNIQUE)",
		"CREATE TABLE c(pid INT CONSTRAINT c_fk REFERENCES p(id))",
		"CREATE INDEX p_ix ON p(k)",
		"COMMENT ON INDEX p_ix IS 'swap comment'",
		"INSERT INTO p VALUES (1, 10), (2, 20)",
		"INSERT INTO c VALUES (1)",
	} {
		enginetest.Run(t, e, q)
	}
	oldPK, _ := btreeRoot(t, e, "p_pk")
	oldUK, _ := btreeRoot(t, e, "p_uk")
	oldIX, _ := btreeRoot(t, e, "p_ix")

	enginetest.Run(t, e, "REINDEX TABLE CONCURRENTLY p")

	newPK, rootPK := btreeRoot(t, e, "p_pk")
	newUK, rootUK := btreeRoot(t, e, "p_uk")
	newIX, rootIX := btreeRoot(t, e, "p_ix")

	if newPK.Address() == oldPK.Address() || newUK.Address() == oldUK.Address() || newIX.Address() == oldIX.Address() {
		t.Fatal("concurrent swap did not assign new OIDs")
	}
	if rootPK == nil || rootUK == nil || rootIX == nil || len(rootPK.Entries) != 2 {
		t.Fatal("concurrent swap lost index roots")
	}
	if newIX.Comment != "swap comment" {
		t.Fatalf("concurrent swap lost index comment: %q", newIX.Comment)
	}
	if newPK.SQLIndex.Constraint == nil || newPK.SQLIndex.Constraint.Index != newPK.Address() {
		t.Fatalf("PK backing constraint not remapped: %+v", newPK.SQLIndex.Constraint)
	}
	parent := e.CatalogRead().MustRelation(newPK.SQLIndex.Parent)
	for _, u := range parent.Constraints.Unique {
		if u.Index == oldPK.Address() || u.Index == oldUK.Address() {
			t.Fatalf("parent unique constraint still references old index: %+v", u)
		}
	}
	childRef := enginetest.RoleTableRef(t, e, "c")
	child := e.CatalogRead().MustRelation(childRef.Address)
	if len(child.Constraints.ForeignKeys) != 1 || child.Constraints.ForeignKeys[0].Index != newPK.Address() {
		t.Fatalf("FK constraint not remapped to new PK index: %+v", child.Constraints.ForeignKeys)
	}
	// Old _ccold descriptors and roots must be cleaned up.
	if e.CatalogRead().Get(oldPK.Address()) != nil || e.CatalogRead().Get(oldUK.Address()) != nil || e.CatalogRead().Get(oldIX.Address()) != nil {
		t.Fatal("old _ccold descriptors not dropped")
	}
	e.Mu.Lock()
	if e.Storage.IndexRoots[oldPK.Address()] != nil || e.Storage.IndexRoots[oldUK.Address()] != nil || e.Storage.IndexRoots[oldIX.Address()] != nil {
		e.Mu.Unlock()
		t.Fatal("old _ccold roots not dropped")
	}
	e.Mu.Unlock()
	enginetest.LockEmpty(t, e)
}
