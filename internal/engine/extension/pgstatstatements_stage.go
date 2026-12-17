package extension

import (
	"fmt"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/parser"
)

func (p *pgStatStatementsProvider) Stage(stage Stage, ext *catalog.Extension, owner authorization.PrincipalRef) error {
	ext.Members = make([]ids.ObjectAddress, 0, 3)
	for slot, name := range []string{"pg_stat_statements", "pg_stat_statements_info", "pg_stat_statements_reset"} {
		oid, err := stage.AllocateOID()
		if err != nil {
			return err
		}
		revision, err := stage.Revision()
		if err != nil {
			return err
		}
		signature := catalog.ProcedureSignature("16")
		symbol := "pg_stat_statements_1_12"
		if slot == 1 {
			signature = ""
			symbol = name
		}
		result := ids.OID(2249)
		if slot == 2 {
			signature, symbol, result = "26,26,20,16", "pg_stat_statements_reset_1_11", 1184
		}
		procedure := &catalog.Procedure{
			ObjectAddress:   ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: oid},
			ObjectNamespace: ext.TargetNamespace,
			Extension:       ext.Address(),
			ObjectRevision:  revision,
			ObjectName:      name,
			Signature:       signature,
			Owner:           owner,
			RoutineKind:     catalog.FunctionRoutine,
			Result:          result,
			Volatility:      expr.Volatile,
			Strict:          true,
			Installed:       pgStatStatementsDeclaration(slot),
			Display:         cDisplay("pg_stat_statements", symbol),
			Implementation:  p,
		}
		if slot == 2 {
			procedure.LiteralDefaults = pgStatStatementsResetDefaults
			routineACL, err := requireRoutineACLStager(stage)
			if err != nil {
				return err
			}
			procedure.ACL, err = routineACL.RoutineCreationACLWithoutPublic(owner, ext.TargetNamespace)
			if err != nil {
				return err
			}
		} else {
			procedure.ACL = stage.CreationRoutineACL(owner, ext.TargetNamespace)
		}
		if err := stageRoutine(stage, procedure, ""); err != nil {
			return err
		}
		if slot == 2 {
			stage.RecordInitialPrivilege(procedure.Address(), 'e', procedure.ACL)
		}
		ext.Members = append(ext.Members, procedure.Address())
	}
	return nil
}
func (*pgStatStatementsProvider) ConsumerViews(version string) ([]consumerView, error) {
	if version != "1.12" {
		return nil, fmt.Errorf("stuntgres: unsupported pg_stat_statements consumer release %q", version)
	}
	declarations := make([]consumerView, 2)
	for i, name := range []string{"pg_stat_statements", "pg_stat_statements_info"} {
		call := parser.FunctionExpr{Name: parser.ObjectName{Parts: []parser.Identifier{{Text: name}}}}
		if i == 0 {
			call.Args = []parser.Expr{parser.LiteralExpr{Value: parser.Value{Kind: parser.BooleanValue, Boolean: true}}}
		}
		declarations[i] = consumerView{
			Statement: &parser.CreateView{
				Name:  parser.ObjectName{Parts: []parser.Identifier{{Text: name}}},
				Query: &parser.Select{Targets: []parser.Expr{parser.StarExpr{}}, From: &parser.FunctionTable{Calls: []parser.FunctionExpr{call}}},
			},
			ACL: []consumerViewACL{{Public: true, Privileges: authorization.SelectPrivilege}},
		}
	}
	return declarations, nil
}
