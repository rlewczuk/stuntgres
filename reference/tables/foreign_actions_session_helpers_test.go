package reference_test

import (
	"database/sql"
	"slices"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

// actionSession is one physical session of a backend whose notices are the
// results that a scenario of referential actions asserts.
type actionSession struct {
	t       *testing.T
	p       *fixture.Pair
	c       *sql.Conn
	su      string // The session user's name, "@su" in expectations.
	notices []fixture.Diagnostic
}

func actionSessions(t *testing.T, roles []string, body func(*actionSession)) {
	fixture.RoleReferenceCleanup(t, roles)
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			a := &actionSession{t: t, p: p}
			_, a.c, _ = fixture.NoticeReferencePool(t, p, b.PG, &a.notices)
			if err := a.c.QueryRowContext(p.Ctx, "SELECT session_user").Scan(&a.su); err != nil {
				t.Fatal(err)
			}
			body(a)
		})
	}
}

func (a *actionSession) exec(queries ...string) {
	a.t.Helper()
	for _, q := range queries {
		if _, err := a.c.ExecContext(a.p.Ctx, q); err != nil {
			a.t.Fatalf("%s: %+v", q, fixture.ExtractDiagnostic(a.t, err))
		}
	}
}

func (a *actionSession) prepared(q string) error {
	s, err := a.c.PrepareContext(a.p.Ctx, q)
	if err != nil {
		return err
	}
	defer s.Close()
	_, err = s.ExecContext(a.p.Ctx)
	return err
}

// refused runs q, which must fail with code and message.
func (a *actionSession) refused(q, code, message string) {
	a.t.Helper()
	_, err := a.c.ExecContext(a.p.Ctx, q)
	if err == nil {
		a.t.Errorf("%s succeeded", q)
		return
	}
	if d := fixture.ExtractDiagnostic(a.t, err); d.Code != code || d.Message != message {
		a.t.Errorf("%s: %s %s", q, d.Code, d.Message)
	}
}

func (a *actionSession) is(want, q string) {
	a.t.Helper()
	var got string
	if err := a.c.QueryRowContext(a.p.Ctx, q).Scan(&got); err != nil {
		a.t.Errorf("%s: %+v", q, fixture.ExtractDiagnostic(a.t, err))
	} else if want = strings.ReplaceAll(want, "@su", a.su); got != want {
		a.t.Errorf("%s\n got %q\nwant %q", q, got, want)
	}
}

// noticed compares and forgets the messages received so far.
func (a *actionSession) noticed(label string, want ...string) {
	a.t.Helper()
	var got []string
	for _, n := range a.notices {
		// stuntgres gives this warning inside functions too.
		if n.Message != "SET LOCAL can only be used in transaction blocks" {
			got = append(got, n.Message)
		}
	}
	a.notices = nil
	want = slices.Clone(want)
	for i := range want {
		want[i] = strings.ReplaceAll(want[i], "@su", a.su)
	}
	if !slices.Equal(got, want) {
		a.t.Errorf("%s: notices\n got %q\nwant %q", label, got, want)
	}
}
