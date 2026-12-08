package reference_test

import (
	"fmt"
	"strings"

	"stuntgres/reference/fixture"
)

// Independent REL_18_6 analyzed-command specification, checked against
// PostgreSQL 18.6. Query/RTE fields
// follow parsenodes.h/outfuncs.c; SetToDefault/SubscriptingRef/OnConflictExpr and
// MergeAction follow primnodes.h. Parser analyze.c, parse_target.c, parse_merge.c
// establish assignment/default, namespace, permission and RETURNING state.
// No source allocator digits or native output are expected-output authority.
func nteInventoryTargetRTE(target int64, alias string, inherit bool, kind string, permission int) string {
	aliasNode, name := "<>", "nte_target"
	if alias != "" {
		aliasNode, name = "{ALIAS :aliasname "+alias+" :colnames <>}", alias
	}
	return fmt.Sprintf("{RANGETBLENTRY :alias %s :eref {ALIAS :aliasname %s :colnames (\"id\" \"v\" \"items\")} :rtekind 0 :relid %d :inh %t :relkind %s :rellockmode 3 :perminfoindex %d :tablesample <> :lateral false :inFromCl false :securityQuals <>}", aliasNode, name, target, inherit, kind, permission)
}

func nteInventoryCommandPermission(relation int64, inherit bool, required int, selected, inserted, updated string) string {
	return fmt.Sprintf("{RTEPERMISSIONINFO :relid %d :inh %t :requiredPerms %d :checkAsUser 0 :selectedCols %s :insertedCols %s :updatedCols %s}", relation, inherit, required, selected, inserted, updated)
}

func nteCommandInventoryQuery(name string, source, target, targetType int64) string {
	v := func(r, a int) string { return fixture.NodeTreeVar(r, a, 23, 0) }
	targetEntry := func(expression string, attribute int, name string) string {
		return nteInventoryTarget(expression, attribute, name, 0, 0)
	}
	one, two := fixture.NodeTreeIntOne, fixture.NodeTreeIntDatum(23, 4, "2 0 0 0 0 0 0 0")
	ref := "({RANGETBLREF :rtindex 1})"
	command, required, inherit := 2, 6, true
	selected, inserted, updated := "(b 8)", "(b)", "(b 9)"
	alias, targets, extraRTE, extraPerms, qual := "", "<>", "", "", "<>"
	from, conflict, mergeActions, mergeJoin := ref, "<>", "<>", "<>"
	oldAlias, newAlias, returningVar := "old", "new", v(1, 1)
	switch name {
	case "insert_values", "insert_select", "conflict_nothing", "conflict_update":
		command, required, inherit, from, updated = 3, 3, false, "<>", "(b)"
		inserted = "(b 8 9)"
		targets = "(" + targetEntry(one, 1, "id") + " " + targetEntry(one, 2, "v") + ")"
		switch name {
		case "insert_values":
			targets = "(" + targetEntry(one, 1, "id") + " " + targetEntry("{SETTODEFAULT :typeId 23 :typeMod -1 :collation 0 :location -1}", 2, "v") + ")"
		case "insert_select":
			childTargets := "(" + nteInventoryTarget(v(1, 1), 1, "a", source, 1) + " " + nteInventoryTarget(v(1, 2), 2, "b", source, 2) + ")"
			child := nteInventorySelect(childTargets, "("+nteInventoryRelation(source, "", 1)+")", "("+nteInventoryPermission(source, "(b 8 9)")+")", ref)
			extraRTE = " " + strings.Replace(nteInventorySubqueryRTE(child, "*SELECT*", "(\"a\" \"b\")", "<>"), ":perminfoindex 0 :lateral false :inFromCl true", ":perminfoindex 0 :lateral false :inFromCl false", 1)
			targets, from = "("+targetEntry(v(2, 1), 1, "id")+" "+targetEntry(v(2, 2), 2, "v")+")", "({RANGETBLREF :rtindex 2})"
		case "conflict_nothing":
			inserted, targets = "(b 8)", "("+targetEntry(one, 1, "id")+")"
			conflict = "{ONCONFLICTEXPR :action 1 :arbiterElems <> :arbiterWhere <> :constraint 0 :onConflictSet <> :onConflictWhere <> :exclRelIndex 0 :exclRelTlist <>}"
		case "conflict_update":
			required, updated = 7, "(b 9)"
			extraRTE = " " + nteInventoryTargetRTE(target, "excluded", false, "c", 2)
			extraPerms = " " + nteInventoryCommandPermission(target, false, 2, "(b 9)", "(b)", "(b)")
			excluded := "(" + targetEntry(v(2, 1), 1, "id") + " " + targetEntry(v(2, 2), 2, "v") + " " + targetEntry(fixture.NodeTreeVar(2, 3, 1007, 0), 3, "items") + " " + strings.Replace(targetEntry(fixture.NodeTreeVar(2, 0, targetType, 0), 0, "<>"), ":resjunk false", ":resjunk true", 1) + ")"
			conflict = "{ONCONFLICTEXPR :action 2 :arbiterElems ({INFERENCEELEM :expr " + v(1, 1) + " :infercollid 0 :inferopclass 0}) :arbiterWhere <> :constraint 0 :onConflictSet (" + targetEntry(v(2, 2), 2, "v") + ") :onConflictWhere <> :exclRelIndex 2 :exclRelTlist " + excluded + "}"
		}
	case "update_from", "delete_using":
		alias, extraRTE = "t", " "+nteInventoryRelation(source, "s", 2)
		from = "({RANGETBLREF :rtindex 1} {RANGETBLREF :rtindex 2})"
		qual = fixture.NodeTreeIntOp(96, 16, v(1, 1), v(2, 1))
		if name == "update_from" {
			targets = "(" + targetEntry(v(2, 2), 2, "v") + ")"
			extraPerms = " " + nteInventoryPermission(source, "(b 8 9)")
		} else {
			command, required, updated = 4, 10, "(b)"
			extraPerms = " " + nteInventoryPermission(source, "(b 8)")
		}
	case "tuple_assignment":
		updated, targets = "(b 8 9)", "("+targetEntry(one, 1, "id")+" "+targetEntry(two, 2, "v")+")"
	case "array_assignment", "slice_assignment":
		updated = "(b 10)"
		upper, lower, assignment := "("+one+")", "<>", two
		if name == "slice_assignment" {
			upper, lower = "("+two+")", "("+one+")"
			assignment = "{ARRAYEXPR :array_typeid 1007 :array_collid 0 :element_typeid 23 :elements (" + one + " " + two + ") :multidims false :list_start -1 :list_end -1 :location -1}"
		}
		subscript := "{SUBSCRIPTINGREF :refcontainertype 1007 :refelemtype 23 :refrestype 1007 :reftypmod -1 :refcollid 0 :refupperindexpr " + upper + " :reflowerindexpr " + lower + " :refexpr " + fixture.NodeTreeVar(1, 3, 1007, 0) + " :refassgnexpr " + assignment + "}"
		targets = "(" + targetEntry(subscript, 3, "items") + ")"
	case "returning_old_new":
		targets = "(" + targetEntry(one, 2, "v") + ")"
		oldAlias, newAlias = "o", "n"
		returningVar = strings.Replace(returningVar, ":varreturningtype 0", ":varreturningtype 2", 1)
	case "merge", "merge_source":
		command, alias, from, updated = 5, "t", "({RANGETBLREF :rtindex 2})", "(b)"
		extraRTE = " " + nteInventoryRelation(source, "s", 2)
		mergeJoin = fixture.NodeTreeIntOp(96, 16, v(1, 1), v(2, 1))
		action := func(match, cmd int, condition, targets string) string {
			return fmt.Sprintf("{MERGEACTION :matchKind %d :commandType %d :override 0 :qual %s :targetList %s :updateColnos <>}", match, cmd, condition, targets)
		}
		if name == "merge" {
			required, inserted, updated = 15, "(b 8 9)", "(b 9)"
			extraPerms = " " + nteInventoryPermission(source, "(b 8 9)")
			condition := fixture.NodeTreeIntOp(521, 16, v(2, 2), fixture.NodeTreeIntDatum(23, 4, "0 0 0 0 0 0 0 0"))
			mergeActions = "(" + action(0, 2, condition, "("+targetEntry(v(2, 2), 2, "v")+")") + " " + action(0, 4, "<>", "<>") + " " + action(2, 3, "<>", "("+targetEntry(v(2, 1), 1, "id")+" "+targetEntry(v(2, 2), 2, "v")+")") + ")"
		} else {
			required = 10
			extraPerms = " " + nteInventoryPermission(source, "(b 8)")
			mergeActions = "(" + action(0, 7, "<>", "<>") + " " + action(1, 4, "<>", "<>") + ")"
		}
	case "modifying_cte":
		// CTE child canSetTag is always false (parse_cte.c:336-340).
		childTargets := "(" + targetEntry(one, 1, "id") + ")"
		childReturning := "(" + nteInventoryTarget(v(1, 1), 1, "id", target, 1) + ")"
		child := nteInventorySelect(childTargets, "("+nteInventoryTargetRTE(target, "", false, "r", 1)+")", "("+nteInventoryCommandPermission(target, false, 3, "(b 8)", "(b 8)", "(b)")+")", "<>", ":commandType 1", ":commandType 3", ":resultRelation 0", ":resultRelation 1", ":canSetTag true", ":canSetTag false", ":returningOldAlias <>", ":returningOldAlias old", ":returningNewAlias <>", ":returningNewAlias new", ":returningList <>", ":returningList "+childReturning)
		cte := "({COMMONTABLEEXPR :ctename changed :aliascolnames <> :ctematerialized 0 :ctequery " + child + " :search_clause <> :cycle_clause <> :location -1 :cterecursive false :cterefcount 1 :ctecolnames (\"id\") :ctecoltypes (o 23) :ctecoltypmods (i -1) :ctecolcollations (o 0)})"
		rte := nteInventoryCTERTE("changed", "(\"id\")", "(o 23)", "(i -1)", "(o 0)", 0, false)
		return nteInventorySelect("("+nteInventoryTarget(v(1, 1), 1, "id", target, 1)+")", "("+rte+")", "<>", ref, ":hasModifyingCTE false", ":hasModifyingCTE true", ":cteList <>", ":cteList "+cte)
	default:
		panic("missing complete command template: " + name)
	}
	rtable := "(" + nteInventoryTargetRTE(target, alias, inherit, "r", 1) + extraRTE + ")"
	permissions := "(" + nteInventoryCommandPermission(target, inherit, required, selected, inserted, updated) + extraPerms + ")"
	returning := "(" + nteInventoryTarget(returningVar, 1, "id", target, 1) + ")"
	fields := []string{":commandType 1", fmt.Sprintf(":commandType %d", command), ":resultRelation 0", ":resultRelation 1", ":quals <>", ":quals " + qual, ":onConflict <>", ":onConflict " + conflict, ":returningOldAlias <>", ":returningOldAlias " + oldAlias, ":returningNewAlias <>", ":returningNewAlias " + newAlias, ":returningList <>", ":returningList " + returning}
	if command == 5 {
		fields = append(fields, ":mergeActionList <>", ":mergeActionList "+mergeActions, ":mergeTargetRelation 0", ":mergeTargetRelation 1", ":mergeJoinCondition <>", ":mergeJoinCondition "+mergeJoin)
	}
	return nteInventorySelect(targets, rtable, permissions, from, fields...)
}

func nteCommandInventoryPayload(name string, source, target, targetType int64) string {
	// BEGIN ATOMIC serializes one ordered statement list inside another list.
	return "((" + nteCommandInventoryQuery(name, source, target, targetType) + "))"
}
