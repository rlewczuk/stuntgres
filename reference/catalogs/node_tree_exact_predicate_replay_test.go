package reference_test

import (
	"bytes"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferenceNodeTreeExactRepresentationReplayPredicates(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			nodeTreeExec(t, p, b,
				"CREATE TABLE nte_pred_event(v integer)",
				"CREATE TABLE nte_pred_gate(v integer)",
				"CREATE TABLE nte_pred_saved(id integer, predicate pg_node_tree)",
				"CREATE POLICY saved_policy ON nte_pred_event USING (EXISTS (SELECT 1 FROM nte_pred_gate WHERE nte_pred_gate.v = nte_pred_event.v))",
				"CREATE RULE saved_old AS ON UPDATE TO nte_pred_event WHERE EXISTS (SELECT 1 FROM nte_pred_gate WHERE nte_pred_gate.v = OLD.v) DO ALSO NOTHING",
				"CREATE RULE saved_new AS ON UPDATE TO nte_pred_event WHERE EXISTS (SELECT 1 FROM nte_pred_gate WHERE nte_pred_gate.v = NEW.v) DO ALSO NOTHING")
			for _, q := range []string{
				"INSERT INTO nte_pred_saved SELECT 1,polqual FROM pg_policy WHERE polrelid='nte_pred_event'::regclass AND polname='saved_policy'",
				"INSERT INTO nte_pred_saved SELECT 2,ev_qual FROM pg_rewrite WHERE ev_class='nte_pred_event'::regclass AND rulename='saved_old'",
				"INSERT INTO nte_pred_saved SELECT 3,ev_qual FROM pg_rewrite WHERE ev_class='nte_pred_event'::regclass AND rulename='saved_new'",
				"INSERT INTO nte_pred_saved SELECT 4,ev_action FROM pg_rewrite WHERE ev_class='nte_pred_event'::regclass AND rulename='saved_old'",
			} {
				fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Exec(q, 1))
			}
			nodeTreeExec(t, p, b,
				"ALTER POLICY saved_policy ON nte_pred_event USING (true)",
				"CREATE OR REPLACE RULE saved_old AS ON UPDATE TO nte_pred_event WHERE FALSE DO ALSO NOTHING")

			check := func(target fixture.Backend, event, gate, outerColumn, innerColumn string) {
				t.Helper()
				for _, pretty := range []bool{false, true} {
					parent := "'" + event + "'::regclass::oid"
					option := ",false"
					where := "(" + gate + "." + innerColumn + " = " + event + "." + outerColumn + ")"
					if pretty {
						option = ",true"
						where = gate + "." + innerColumn + " = " + event + "." + outerColumn
					}
					want := "(EXISTS ( SELECT 1\n   FROM " + gate + "\n  WHERE " + where + "))"
					q := "SELECT pg_get_expr(predicate," + parent + option + ") AS expression FROM nte_pred_saved WHERE id IN (1,2) ORDER BY id"
					fixture.RunStep(t, p.Ctx, target.DB, target.Recorder, fixture.Prepared(fixture.Select(q, []string{"expression"}, []string{"TEXT"}, [][]any{{want}, {want}})))
				}
				for _, tc := range []struct{ query, message string }{
					{"SELECT pg_get_expr(predicate,0) FROM nte_pred_saved WHERE id=2", "expression contains variables"},
					{"SELECT pg_get_expr(predicate,'" + event + "'::regclass::oid) FROM nte_pred_saved WHERE id=3", "expression contains variables of more than one relation"},
					{"SELECT pg_get_expr(predicate,4294967295::oid) FROM nte_pred_saved WHERE id=4", "input is a query, not an expression"},
				} {
					s := fixture.ImplicitError(tc.query, fixture.Diagnostic{Code: "22023", Message: tc.message})
					s.SelectRows, s.ErrorStage = true, "execute"
					fixture.RunStep(t, p.Ctx, target.DB, target.Recorder, s)
				}
			}
			check(b, "nte_pred_event", "nte_pred_gate", "v", "v")
			target := b
			if !b.PG {
				var script bytes.Buffer
				if err := stuntgres.Dump(p.Ctx, p.Native, &script); err != nil {
					t.Fatal(err)
				}
				connector, err := stuntgres.NewDriver().OpenConnector("nte_predicate_destination")
				if err != nil {
					t.Fatal(err)
				}
				raw := sql.OpenDB(connector)
				defer raw.Close()
				pool, recorder := fixture.RecordedNativePool(t, connector)
				if err := stuntgres.Restore(p.Ctx, raw, bytes.NewReader(script.Bytes())); err != nil {
					t.Fatal(err)
				}
				target = fixture.Backend{Name: "independent_destination", DB: pool, Recorder: recorder}
				if err := stuntgres.Restore(p.Ctx, raw, strings.NewReader(changeReplayPredicate(t, script.String()))); err == nil {
					t.Fatal("Restore published a qualification that disagreed with its exact tree")
				}
				check(target, "nte_pred_event", "nte_pred_gate", "v", "v")
			}
			nodeTreeExec(t, p, target,
				"ALTER TABLE nte_pred_gate RENAME TO nte_pred_gate_next",
				"ALTER TABLE nte_pred_gate_next RENAME COLUMN v TO amount",
				"ALTER TABLE nte_pred_event RENAME TO nte_pred_event_next",
				"ALTER TABLE nte_pred_event_next RENAME COLUMN v TO value")
			check(target, "nte_pred_event_next", "nte_pred_gate_next", "value", "amount")
		})
	}
}

func changeReplayPredicate(t *testing.T, script string) string {
	t.Helper()
	const prefix = "-- stuntgres-domain-null-v1 "
	for _, line := range strings.Split(script, "\n") {
		if !strings.HasPrefix(line, prefix) {
			continue
		}
		raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(line, prefix))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(raw, []byte(`"predicate":{"relation":`)) {
			continue
		}
		var envelope struct {
			Cells []struct {
				Value struct {
					Tree struct {
						Presentation struct {
							Predicate struct {
								Expression string `json:"expression"`
							} `json:"predicate"`
						} `json:"presentation"`
					} `json:"exact_tree"`
				} `json:"value"`
			} `json:"cells"`
		}
		if err := json.Unmarshal(raw, &envelope); err != nil {
			t.Fatal(err)
		}
		for _, cell := range envelope.Cells {
			source := cell.Value.Tree.Presentation.Predicate.Expression
			if source == "" {
				continue
			}
			before, err := json.Marshal(source)
			if err != nil {
				t.Fatal(err)
			}
			original := append([]byte(`"expression":`), before...)
			revised := bytes.Replace(raw, original, []byte(`"expression":"TRUE"`), 1)
			if bytes.Equal(revised, raw) {
				t.Fatal("replay predicate expression was not replaced")
			}
			return strings.Replace(script, line, prefix+base64.StdEncoding.EncodeToString(revised), 1)
		}
	}
	t.Fatal("Dump did not include a contextual replay predicate")
	return ""
}
