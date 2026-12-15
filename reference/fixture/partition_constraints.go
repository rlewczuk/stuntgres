package fixture

func PartitionConstraintDuplicate(query, leaf, index, detail string, args ...any) Step {
	s := RangePartitionError(query, "23505", "duplicate key value violates unique constraint \""+index+"\"", Diagnostic{
		Detail: detail, Schema: "public", Table: leaf, Constraint: index,
	})
	s.Args = args
	return s
}

func PartitionConstraintIndexState(name string, valid bool) Step {
	return Select("SELECT indisunique,indisvalid,indisready,indislive FROM pg_index WHERE indexrelid='"+name+"'::regclass::OID",
		[]string{"indisunique", "indisvalid", "indisready", "indislive"}, []string{"BOOL", "BOOL", "BOOL", "BOOL"}, [][]any{{true, valid, true, true}})
}

func PartitionConstraintEdge(child, parent, table string) Step {
	return Select("SELECT deptype FROM pg_depend WHERE classid='pg_class'::regclass::OID AND objid='"+child+"'::regclass::OID AND ((refobjid='"+parent+"'::regclass::OID AND deptype='P') OR (refobjid='"+table+"'::regclass::OID AND deptype='S')) ORDER BY deptype",
		[]string{"deptype"}, []string{"CHAR"}, [][]any{{"P"}, {"S"}})
}
