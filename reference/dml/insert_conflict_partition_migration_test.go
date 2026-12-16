package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceInsertConflictPartitionMigration(t *testing.T) {
	t.Run("backfill_select_do_nothing", func(t *testing.T) {
		insertConflictSteps(t,
			fixture.Exec("CREATE TABLE olap_v1(inserted_at timestamptz NOT NULL, id bigint NOT NULL, status int, PRIMARY KEY(inserted_at,id)) PARTITION BY RANGE(inserted_at)", 0),
			fixture.Exec("CREATE TABLE olap_v1_202601 PARTITION OF olap_v1 FOR VALUES FROM('2026-01-01') TO('2026-02-01')", 0),
			fixture.Exec("CREATE TABLE olap_v1_202602 PARTITION OF olap_v1 FOR VALUES FROM('2026-02-01') TO('2026-03-01')", 0),
			fixture.Exec("CREATE TABLE olap_old(inserted_at timestamptz, id bigint, status int)", 0),
			fixture.Exec("INSERT INTO olap_old VALUES('2026-01-02',1,10),('2026-01-03',2,20),('2026-02-04',3,30)", 3),
			fixture.Exec("INSERT INTO olap_v1(inserted_at,id,status) SELECT inserted_at,id,status FROM olap_old ON CONFLICT DO NOTHING", 3),
			fixture.Exec("INSERT INTO olap_v1(inserted_at,id,status) SELECT inserted_at,id,status FROM olap_old ON CONFLICT DO NOTHING", 0),
			fixture.Exec("INSERT INTO olap_old VALUES('2026-01-02',1,99),('2026-02-05',4,40)", 2),
			fixture.Exec("INSERT INTO olap_v1(inserted_at,id,status) SELECT inserted_at,id,status FROM olap_old ON CONFLICT DO NOTHING", 1),
			fixture.Select("SELECT id,status FROM olap_v1 ORDER BY inserted_at,id", []string{"id", "status"}, []string{"INT8", "INT4"}, [][]any{
				{int64(1), int64(10)}, {int64(2), int64(20)}, {int64(3), int64(30)}, {int64(4), int64(40)},
			}),
			fixture.Select("SELECT count(*) AS n FROM olap_v1_202601", []string{"n"}, []string{"INT8"}, [][]any{{int64(2)}}),
			fixture.Select("SELECT count(*) AS n FROM olap_v1_202602", []string{"n"}, []string{"INT8"}, [][]any{{int64(2)}}))
	})
	t.Run("mirror_trigger_do_update", func(t *testing.T) {
		insertConflictSteps(t,
			fixture.Exec("CREATE TABLE mirror_src(inserted_at timestamptz NOT NULL, id bigint NOT NULL, status int)", 0),
			fixture.Exec("CREATE TABLE mirror_v1(inserted_at timestamptz NOT NULL, id bigint NOT NULL, status int, PRIMARY KEY(inserted_at,id)) PARTITION BY RANGE(inserted_at)", 0),
			fixture.Exec("CREATE TABLE mirror_v1_202601 PARTITION OF mirror_v1 FOR VALUES FROM('2026-01-01') TO('2026-02-01')", 0),
			fixture.Exec("CREATE TABLE mirror_v1_202602 PARTITION OF mirror_v1 FOR VALUES FROM('2026-02-01') TO('2026-03-01')", 0),
			fixture.Exec("CREATE FUNCTION mirror_fn() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN INSERT INTO mirror_v1(inserted_at,id,status) VALUES(NEW.inserted_at,NEW.id,NEW.status) ON CONFLICT(inserted_at,id) DO UPDATE SET status=EXCLUDED.status; RETURN NEW; END$$", 0),
			fixture.Exec("CREATE TRIGGER mirror_src_ins AFTER INSERT ON mirror_src FOR EACH ROW EXECUTE FUNCTION mirror_fn()", 0),
			fixture.Exec("INSERT INTO mirror_src VALUES('2026-01-02',1,10)", 1),
			fixture.Exec("INSERT INTO mirror_src VALUES('2026-01-02',1,20)", 1),
			fixture.Exec("INSERT INTO mirror_src VALUES('2026-02-02',2,30)", 1),
			fixture.Exec("INSERT INTO mirror_src VALUES('2026-02-02',2,40)", 1),
			fixture.Select("SELECT id,status FROM mirror_v1 ORDER BY inserted_at,id", []string{"id", "status"}, []string{"INT8", "INT4"}, [][]any{
				{int64(1), int64(20)}, {int64(2), int64(40)},
			}))
	})
}
