package reference_test

import (
	"database/sql"
	"fmt"
	"reflect"
	"stuntgres/reference/fixture"
	"sync"
	"testing"
)

// Sessions that create a view through one shared function body at the same
// time do not write the statement it holds.
func TestReferenceStoredBindConcurrent(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			run := func(steps ...fixture.Step) { ruleRun(t, p, b, false, steps...) }
			run(storedBindSetup()...)
			run(storedBindFunction("CREATE VIEW ho AS SELECT u,count(*) FROM (SELECT upper(userid) AS u FROM public.posts) q GROUP BY u ORDER BY u"))
			var connections []*sql.Conn
			for i := range 2 {
				schema := fmt.Sprintf("s%d", i+1)
				run(fixture.Exec("CREATE SCHEMA "+schema, 0))
				conn, err := b.DB.Conn(p.Ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer conn.Close()
				if _, err := conn.ExecContext(p.Ctx, "SET search_path TO "+schema+",public"); err != nil {
					t.Fatal(err)
				}
				connections = append(connections, conn)
			}
			start := make(chan struct{})
			var workers sync.WaitGroup
			for _, conn := range connections {
				workers.Go(func() {
					<-start
					for range 20 {
						if err := storedBindRound(p, conn); err != nil {
							t.Error(err)
							return
						}
					}
				})
			}
			close(start)
			workers.Wait()
			run(fixture.Exec("DROP SCHEMA s1,s2 CASCADE", 0))
		})
	}
}

// storedBindRound creates the view, reads it and drops it.
func storedBindRound(p *fixture.Pair, conn *sql.Conn) error {
	var result string
	if err := conn.QueryRowContext(p.Ctx, "SELECT mk()").Scan(&result); err != nil {
		return err
	}
	if result != "created" {
		return fmt.Errorf("mk: %s", result)
	}
	rows, err := conn.QueryContext(p.Ctx, "SELECT u,count FROM ho")
	if err != nil {
		return err
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var name string
		var count int
		if err := rows.Scan(&name, &count); err != nil {
			return err
		}
		got = append(got, fmt.Sprintf("%s=%d", name, count))
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if want := []string{"A=1", "B=1", "C=1"}; !reflect.DeepEqual(got, want) {
		return fmt.Errorf("view rows got %v want %v", got, want)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	_, err = conn.ExecContext(p.Ctx, "DROP VIEW ho")
	return err
}
