package reference_test

import (
	"strings"
	"testing"
	"stuntgres/reference/fixture"
)

func valueSizeStorageRows(table string, sizes []int64) fixture.Step {
	rows := make([][]any,len(sizes));for i,n := range sizes { rows[i]=[]any{int64(i+1),n,n,nil,nil} }
	return fixture.Select("SELECT id,pg_column_size(t) AS n,pg_column_size(b) AS m,pg_column_compression(t) AS c,pg_column_toast_chunk_id(b) AS k FROM "+table+" ORDER BY id",[]string{"id","n","m","c","k"},[]string{"INT4","INT4","INT4","TEXT","OID"},rows)
}

func TestReferenceValueSizeStorage(t *testing.T) {
	p:=fixture.NewScenario(t)
	for _,table:=range []string{"value_size_cells","value_size_plain"} {
		p.Step(t,fixture.Exec("CREATE TABLE "+table+"(id integer,t text,b bytea)",0))
		if table=="value_size_plain" {
			p.Step(t,fixture.Exec("ALTER TABLE "+table+" ALTER COLUMN t SET STORAGE PLAIN",0))
			p.Step(t,fixture.Exec("ALTER TABLE "+table+" ALTER COLUMN b SET STORAGE PLAIN",0))
		}
		for i,length:=range []int{0,3,126,127} {
			p.Step(t,fixture.Prepared(fixture.Exec("INSERT INTO "+table+"(id,t,b) VALUES($1::integer,$2::text,$3::bytea)",1,i+1,strings.Repeat("a",length),[]byte(strings.Repeat("a",length)))))
		}
		// INSERT tuple formation inherits type-level typstorage (heaptuple.c),
		// so both EXTENDED and PLAIN columns short-pack fresh INSERTs <= 126 bytes.
		sizes:=[]int64{1,4,127,131}
		step:=valueSizeStorageRows(table,sizes);p.Step(t,step);p.Step(t,fixture.Prepared(step))
	}
	p.Step(t,fixture.Exec("CREATE VIEW value_size_projection AS SELECT id,t,b FROM value_size_cells",0))
	for _,expression:=range []string{"t","t::text","CASE WHEN id=2 THEN t ELSE NULL END","COALESCE(t,'fallback')"} {
		q:="SELECT pg_column_size("+expression+") AS n FROM value_size_cells WHERE id=2"
		step:=fixture.Select(q,[]string{"n"},[]string{"INT4"},[][]any{{int64(4)}});p.Step(t,step);p.Step(t,fixture.Prepared(step))
	}
	for _,from:=range []string{"value_size_projection","(SELECT id,t FROM value_size_cells) AS s"} {
		p.Step(t,fixture.Select("SELECT pg_column_size(t) AS n FROM "+from+" WHERE id=2",[]string{"n"},[]string{"INT4"},[][]any{{int64(4)}}))
	}
	p.Step(t,fixture.Select("SELECT pg_column_size(t || '') AS n FROM value_size_cells WHERE id=2",[]string{"n"},[]string{"INT4"},[][]any{{int64(7)}}))
	p.Step(t,fixture.Exec("ALTER TABLE value_size_cells ALTER COLUMN t SET STORAGE PLAIN",0))
	p.Step(t,fixture.Select("SELECT pg_column_size(t) AS n FROM value_size_cells WHERE id=2",[]string{"n"},[]string{"INT4"},[][]any{{int64(4)}}))
	p.Step(t,fixture.Exec("UPDATE value_size_cells SET t=t || '' WHERE id=2",1))
	p.Step(t,fixture.Select("SELECT pg_column_size(t) AS n FROM value_size_cells WHERE id=2",[]string{"n"},[]string{"INT4"},[][]any{{int64(7)}}))
	p.Step(t,fixture.Exec("CREATE TABLE value_size_copy AS SELECT id,t,b FROM value_size_plain",4))
	// CTAS preserves existing long source datums only until destination heap
	// formation, which short-packs them under its own default policy.
	p.Step(t,valueSizeStorageRows("value_size_copy",[]int64{1,4,127,131}))
	p.Step(t,fixture.Exec("INSERT INTO value_size_plain(id,t,b) SELECT id+10,t,b FROM value_size_cells WHERE id=2",1))
	p.Step(t,fixture.Select("SELECT pg_column_size(t) AS n,pg_column_size(b) AS m FROM value_size_plain WHERE id=12",[]string{"n","m"},[]string{"INT4","INT4"},[][]any{{int64(4),int64(4)}}))
}
