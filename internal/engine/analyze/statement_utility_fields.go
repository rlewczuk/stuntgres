package analyze

// Explicit REL_18_6 raw utility selections. Fields are read statically; new
// statement types cannot inherit a reflection/hash-all fallback.
func (j *StatementJumble) utilityStatementFields(node any, anchor *int) bool {
	return j.utilityQueryStatementFields(node, anchor) ||
		j.utilitySessionStatementFields(node, anchor) ||
		j.utilityTableStatementFields(node, anchor) ||
		j.utilityViewStatementFields(node, anchor) ||
		j.utilityRoleStatementFields(node, anchor) ||
		j.utilityTypeStatementFields(node, anchor) ||
		j.utilityRoutineStatementFields(node, anchor) ||
		j.utilitySchemaStatementFields(node, anchor)
}
