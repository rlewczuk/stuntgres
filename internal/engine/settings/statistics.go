package settings

import "stuntgres/internal/sqlstate"

// CheckStatistics validates an explicit assignment against its effective peers.
// Restoring a previously accepted value does not rerun this check.
func CheckStatistics(name string, value *Value, current func(string) Value) error {
	if value == nil || !value.Boolean {
		return nil
	}
	var detail string
	switch name {
	case "log_statement_stats":
		if !current("log_parser_stats").Boolean && !current("log_planner_stats").Boolean && !current("log_executor_stats").Boolean {
			return nil
		}
		detail = `Cannot enable "log_statement_stats" when "log_parser_stats", "log_planner_stats", or "log_executor_stats" is true.`
	case "log_parser_stats", "log_planner_stats", "log_executor_stats":
		if !current("log_statement_stats").Boolean {
			return nil
		}
		detail = `Cannot enable parameter when "log_statement_stats" is true.`
	default:
		return nil
	}
	return &sqlstate.Error{
		Severity:            "ERROR",
		SeverityUnlocalized: "ERROR",
		Code:                "22023",
		Message:             `invalid value for parameter "` + name + `": 1`,
		Detail:              detail,
	}
}
