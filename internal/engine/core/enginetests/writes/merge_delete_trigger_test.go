package writes_test

import (
	"context"
	"testing"
	"time"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/enginetest"
)

// MERGE follows a nested command's update to the latest version. Admission of
// its DELETE must accept that version instead of asking for a recheck forever.
func TestMergeDeleteAfterTriggerUpdateCompletes(t *testing.T) {
	e := engine.New()
	enginetest.Run(t, e, "CREATE TABLE s(id int PRIMARY KEY, v int)")
	enginetest.Run(t, e, "INSERT INTO s VALUES (1,0),(2,0),(3,0)")
	enginetest.Run(t, e, "CREATE FUNCTION bf() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF OLD.id=2 THEN UPDATE s SET v=v+100 WHERE id=3; END IF; RETURN OLD; END $$")
	enginetest.Run(t, e, "CREATE TRIGGER t BEFORE DELETE ON s FOR EACH ROW EXECUTE FUNCTION bf()")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	merge := enginetest.Statement(t, "MERGE INTO s USING (VALUES(1),(2),(3)) q(id) ON s.id=q.id WHEN MATCHED THEN DELETE")
	_, err := enginetest.Execute(e, ctx, merge, nil)
	// PostgreSQL rejects this statement with 27000, which MERGE does not raise
	// yet; only its completion is asserted here.
	if ctx.Err() != nil {
		t.Fatal("MERGE did not complete:", err)
	}
}
