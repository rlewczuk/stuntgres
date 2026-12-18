package settings

// CheckStatistics validates an explicit assignment against its effective peers.
// Restoring a previously accepted value does not rerun this check.
func CheckStatistics(name string, value *Value, current func(string) Value) error {
	if value == nil || !value.Boolean {
		return nil
	}
	if b := lookupBehavior(name); b.StatisticsCheck != nil {
		return b.StatisticsCheck(name, current)
	}
	return nil
}
