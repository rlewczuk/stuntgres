package reference_test

import (
	"database/sql"
	"stuntgres/reference/fixture"
	"testing"
)

func TestReferencePageinspectGISTRecords(t *testing.T) {
	gistCase(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		expected := []string{
			`(12345678/9ABCDEF0,1020304/5060708,4294967295,{leaf})`,
			`(1,"(65538,3)",40,f,"\\x` + gistPointHex + `")`,
			`(1,"(65538,3)",40,f,"(p)=(""(4,5),(1,2)"")")`,
		}
		for i, name := range gistMembers {
			query := "SELECT gist_part." + name + "($1"
			args := []any{gistImage(1, gistPointTuple())}
			if i == 2 {
				query += ",$2::regclass"
				args = append(args, "gist_idx")
			}
			query += ")"
			s := fixture.Select(query, []string{name}, []string{"RECORD"}, [][]any{{expected[i]}}, args...)
			s.Bag = i > 0
			gistBoth(t, p, b, c, gistMetadata(s, b.PG, false))
			empty := s
			empty.Query += " WHERE false"
			empty.Rows = nil
			gistBoth(t, p, b, c, gistMetadata(empty, b.PG, false))
			// ColumnType descriptors outlive both iteration exhaustion and Rows.Close.
			checkRetained := func(prepared bool) {
				var rows *sql.Rows
				var err error
				if prepared {
					st, e := c.PrepareContext(p.Ctx, query)
					if e != nil {
						t.Fatal(e)
					}
					defer st.Close()
					rows, err = st.QueryContext(p.Ctx, args...)
				} else {
					rows, err = c.QueryContext(p.Ctx, query, args...)
				}
				if err != nil {
					t.Fatal(err)
				}
				defer rows.Close()
				columns, err := rows.ColumnTypes()
				if err != nil {
					t.Fatal(err)
				}
				gistCheckColumns(t, columns, s.Columns, s.Types, b.PG, false)
				count := 0
				for rows.Next() {
					var text any
					if err := rows.Scan(&text); err != nil {
						t.Fatal(err)
					}
					if fixture.Normalize(text) != expected[i] {
						t.Fatal("retained record", text, expected[i])
					}
					count++
				}
				if err := rows.Err(); err != nil {
					t.Fatal(err)
				}
				if count != 1 {
					t.Fatal("record cardinality", count)
				}
				if err := rows.Close(); err != nil {
					t.Fatal(err)
				}
				gistCheckColumns(t, columns, s.Columns, s.Types, b.PG, false)
			}
			checkRetained(false)
			checkRetained(true)
		}
	})
}
