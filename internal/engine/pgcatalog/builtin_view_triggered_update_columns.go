package pgcatalog

// Released TRIGGERED_UPDATE_COLUMNS display metadata; the captured producer owns execution.
var triggeredUpdateColumnsBuiltinView = builtinView{
	oid:         InfoTriggeredUpdateColumnsOID,
	parts:       triggeredUpdateColumnsViewParts(false),
	prettyParts: triggeredUpdateColumnsViewParts(true),
}

func triggeredUpdateColumnsViewParts(pretty bool) []builtinViewPart {
	castStart, castEnd := "(", ")::"
	where, and := "  WHERE ((", ") AND ("
	andAttrs, andNoInternal := ") AND ((", ")) AND (NOT "
	andNoOtherTemp, andOwner, end := ") AND (NOT ", ")) AND (", ")));"
	if pretty {
		castStart, castEnd = "", "::"
		where, and = "  WHERE ", " AND "
		andAttrs, andNoInternal = " AND ", " AND NOT "
		andNoOtherTemp, andOwner, end = " AND NOT ", ") AND (", "));"
	}
	return []builtinViewPart{
		viewTargetsStart(),
		viewText(castStart), viewRoutine("current_database", ""), viewText("()" + castEnd), viewDomain("information_schema.sql_identifier"), viewText(" AS "), viewIdentifier("trigger_catalog"),
		viewTargetSeparator(),
		viewText(castStart), viewIdentifier("n"), viewText("."), viewIdentifier("nspname"), viewText(castEnd), viewDomain("information_schema.sql_identifier"), viewText(" AS "), viewIdentifier("trigger_schema"),
		viewTargetSeparator(),
		viewText(castStart), viewIdentifier("t"), viewText("."), viewIdentifier("tgname"), viewText(castEnd), viewDomain("information_schema.sql_identifier"), viewText(" AS "), viewIdentifier("trigger_name"),
		viewTargetSeparator(),
		viewText(castStart), viewRoutine("current_database", ""), viewText("()" + castEnd), viewDomain("information_schema.sql_identifier"), viewText(" AS "), viewIdentifier("event_object_catalog"),
		viewTargetSeparator(),
		viewText(castStart), viewIdentifier("n"), viewText("."), viewIdentifier("nspname"), viewText(castEnd), viewDomain("information_schema.sql_identifier"), viewText(" AS "), viewIdentifier("event_object_schema"),
		viewTargetSeparator(),
		viewText(castStart), viewIdentifier("c"), viewText("."), viewIdentifier("relname"), viewText(castEnd), viewDomain("information_schema.sql_identifier"), viewText(" AS "), viewIdentifier("event_object_table"),
		viewTargetSeparator(),
		viewText(castStart), viewIdentifier("a"), viewText("."), viewIdentifier("attname"), viewText(castEnd), viewDomain("information_schema.sql_identifier"), viewText(" AS "), viewIdentifier("event_object_column"),
		viewTargetsEnd(),
		viewListStart("\n   FROM "), viewClass("pg_namespace"), viewText(" "), viewIdentifier("n"),
		viewTargetSeparator(), viewClass("pg_class"), viewText(" "), viewIdentifier("c"),
		viewTargetSeparator(), viewClass("pg_trigger"), viewText(" "), viewIdentifier("t"),
		viewTargetSeparator(), viewText("("), viewTargetsStart(), viewIdentifier("ta0"), viewText("."), viewIdentifier("tgoid"),
		viewListSeparator(",\n            "), viewText("("), viewIdentifier("ta0"), viewText("."), viewIdentifier("tgat"), viewText(")."), viewIdentifier("x"), viewText(" AS "), viewIdentifier("tgattnum"),
		viewListSeparator(",\n            "), viewText("("), viewIdentifier("ta0"), viewText("."), viewIdentifier("tgat"), viewText(")."), viewIdentifier("n"), viewText(" AS "), viewIdentifier("tgattpos"),
		viewTargetsEnd(),
		viewText("\n           FROM ("), viewTargetsStart(), viewIdentifier("pg_trigger"), viewText("."), viewIdentifier("oid"), viewText(" AS "), viewIdentifier("tgoid"),
		viewListSeparator(",\n                    "), viewRoutine("information_schema._pg_expandarray", "2277"), viewText("("), viewIdentifier("pg_trigger"), viewText("."), viewIdentifier("tgattr"), viewText(") AS "), viewIdentifier("tgat"),
		viewTargetsEnd(),
		viewText("\n                   FROM "), viewClass("pg_trigger"), viewText(") "), viewIdentifier("ta0"), viewText(") "), viewIdentifier("ta"),
		viewTargetSeparator(), viewClass("pg_attribute"), viewText(" "), viewIdentifier("a"),
		viewTargetsEnd(),
		viewText("\n" + where), viewIdentifier("n"), viewText("."), viewIdentifier("oid"), viewText(" = "), viewIdentifier("c"), viewText("."), viewIdentifier("relnamespace"),
		viewText(and), viewIdentifier("c"), viewText("."), viewIdentifier("oid"), viewText(" = "), viewIdentifier("t"), viewText("."), viewIdentifier("tgrelid"),
		viewText(and), viewIdentifier("t"), viewText("."), viewIdentifier("oid"), viewText(" = "), viewIdentifier("ta"), viewText("."), viewIdentifier("tgoid"),
		viewText(andAttrs), viewIdentifier("a"), viewText("."), viewIdentifier("attrelid"), viewText(" = "), viewIdentifier("t"), viewText("."), viewIdentifier("tgrelid"),
		viewText(and), viewIdentifier("a"), viewText("."), viewIdentifier("attnum"), viewText(" = "), viewIdentifier("ta"), viewText("."), viewIdentifier("tgattnum"),
		viewText(andNoInternal), viewIdentifier("t"), viewText("."), viewIdentifier("tgisinternal"),
		viewText(andNoOtherTemp), viewRoutine("pg_is_other_temp_schema", "26"), viewText("("), viewIdentifier("n"), viewText("."), viewIdentifier("oid"),
		viewText(andOwner), viewRoutine("pg_has_role", "26,25"), viewText("("), viewIdentifier("c"), viewText("."), viewIdentifier("relowner"), viewText(", 'USAGE'::"), viewType("text"),
		viewText(") OR "), viewRoutine("has_column_privilege", "26,21,25"), viewText("("), viewIdentifier("c"), viewText("."), viewIdentifier("oid"), viewText(", "), viewIdentifier("a"), viewText("."), viewIdentifier("attnum"), viewText(", 'INSERT, UPDATE, REFERENCES'::"), viewType("text"), viewText(end),
	}
}
