package reference_test

import (
	"fmt"
	"strings"

	"stuntgres/reference/fixture"
)

func nteTarget(expression string, number int, name string, origin int64, attribute, sort int, junk bool) string {
	return fmt.Sprintf("{TARGETENTRY :expr %s :resno %d :resname %s :ressortgroupref %d :resorigtbl %d :resorigcol %d :resjunk %t}", expression, number, name, sort, origin, attribute, junk)
}
func nteList(nodes ...string) string {
	if len(nodes) == 0 {
		return "<>"
	}
	return "(" + strings.Join(nodes, " ") + ")"
}
func nteAlias(name string, columns []string) string {
	quoted := make([]string, len(columns))
	for i, column := range columns {
		quoted[i] = `"` + column + `"`
	}
	return "{ALIAS :aliasname " + name + " :colnames " + nteList(quoted...) + "}"
}
func nteRelationRTE(relation int64, name, alias string, columns []string, permission int, inh, inFrom bool) string {
	aliasNode := "<>"
	if alias != "" {
		aliasNode = nteAlias(alias, nil)
		name = alias
	}
	return fmt.Sprintf("{RANGETBLENTRY :alias %s :eref %s :rtekind 0 :relid %d :inh %t :relkind r :rellockmode 1 :perminfoindex %d :tablesample <> :lateral false :inFromCl %t :securityQuals <>}", aliasNode, nteAlias(name, columns), relation, inh, permission, inFrom)
}
func nteFunctionRTE(name, alias string, columns []string, function string) string {
	aliasNode := "<>"
	if alias != "" {
		aliasNode = nteAlias(alias, nil)
		name = alias
	}
	return "{RANGETBLENTRY :alias " + aliasNode + " :eref " + nteAlias(name, columns) + " :rtekind 3 :functions ({RANGETBLFUNCTION :funcexpr " + function + fmt.Sprintf(" :funccolcount %d :funccolnames <> :funccoltypes <> :funccoltypmods <> :funccolcollations <> :funcparams (b)}) :funcordinality false :lateral false :inFromCl true :securityQuals <>}", len(columns))
}
func ntePermission(relation int64, inh bool, selected string) string {
	return fmt.Sprintf("{RTEPERMISSIONINFO :relid %d :inh %t :requiredPerms 2 :checkAsUser 0 :selectedCols %s :insertedCols (b) :updatedCols (b)}", relation, inh, selected)
}
func nteReference(index int) string { return fmt.Sprintf("{RANGETBLREF :rtindex %d}", index) }
func nteSelectQuery(rtable, permissions, from, qualification string, targets []string, sublinks bool) string {
	return fmt.Sprintf("{QUERY :commandType 1 :querySource 0 :canSetTag true :utilityStmt <> :resultRelation 0 :hasAggs false :hasWindowFuncs false :hasTargetSRFs false :hasSubLinks %t :hasDistinctOn false :hasRecursive false :hasModifyingCTE false :hasForUpdate false :hasRowSecurity false :hasGroupRTE false :isReturn false :cteList <> :rtable %s :rteperminfos %s :jointree {FROMEXPR :fromlist %s :quals %s} :mergeActionList <> :mergeTargetRelation 0 :mergeJoinCondition <> :targetList %s :override 0 :onConflict <> :returningOldAlias <> :returningNewAlias <> :returningList <> :groupClause <> :groupDistinct false :groupingSets <> :havingQual <> :windowClause <> :distinctClause <> :sortClause <> :limitOffset <> :limitCount <> :limitOption 0 :rowMarks <> :setOperations <> :constraintDeps <> :withCheckOptions <> :stmt_location -1 :stmt_len -1}", sublinks, rtable, permissions, from, qualification, nteList(targets...))
}
func nteSubLink(kind int, query string) string {
	return fmt.Sprintf("{SUBLINK :subLinkType %d :subLinkId 0 :testexpr <> :operName <> :subselect %s :location -1}", kind, query)
}
func nteVarLevel(varno, attnum int, typ, coll int64, level int) string {
	return strings.Replace(fixture.NodeTreeVar(varno, attnum, typ, coll), ":varlevelsup 0", fmt.Sprintf(":varlevelsup %d", level), 1)
}
func nteBoolAnd(clauses ...string) string {
	return "{BOOLEXPR :boolop and :args " + nteList(clauses...) + " :location -1}"
}
func nteText(value string) string {
	length := len(value) + 4
	physical := make([]byte, 4, length)
	for i := range physical {
		physical[i] = byte(uint32(length<<2) >> (8 * i))
	}
	physical = append(physical, []byte(value)...)
	tokens := make([]string, len(physical))
	for i, value := range physical {
		tokens[i] = nteSignedByte(value)
	}
	return nteTextConst(length, strings.Join(tokens, " "))
}
