package analyze

func (j *StatementJumble) utilityDatabaseOption(name, value string, defaultValue, numeric bool) {
	j.text("DatabaseOption")
	j.text(name)
	j.text(value)
	j.flag(defaultValue)
	j.flag(numeric)
}

// Explicit REL_18_6 nested syntax selections. Source/capability/diagnostic
// bookkeeping has no released selected field. Keep this closed inventory
// paired with parser/analyze owner coverage, not exported-field reflection.
// parser.Expr holds its expression types by value, so each of them has a value
// case that forwards to its pointer case; every other node arrives by address.
func (j *StatementJumble) utilitySyntaxFields(node any, anchor *int) bool {
	return j.utilityNameSyntaxFields(node, anchor) ||
		j.utilityExpressionSyntaxFields(node, anchor) ||
		j.utilityQuerySyntaxFields(node, anchor) ||
		j.utilityTableSyntaxFields(node, anchor) ||
		j.utilityJSONXMLSyntaxFields(node, anchor) ||
		j.utilityObjectSyntaxFields(node, anchor)
}
