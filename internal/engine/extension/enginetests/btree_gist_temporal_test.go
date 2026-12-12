package enginetests_test

import (
	"bytes"
	"errors"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func TestBtreeGiSTTemporalBinding(t *testing.T) {
	e := engine.New()
	before := e.CatalogRead()
	enginetest.Run(t, e, "CREATE EXTENSION btree_gist VERSION '1.8'")
	view := e.CatalogRead()
	for _, witness := range []struct {
		input      ids.OID
		name       string
		search     [6]ids.OID
		length     int16
		distance   bool
		distResult ids.OID
	}{
		{1082, "gist_date_ops", [6]ids.OID{1095, 1096, 1093, 1098, 1097, 1094}, 8, true, 23},
		{1083, "gist_time_ops", [6]ids.OID{1110, 1111, 1108, 1113, 1112, 1109}, 16, true, 1186},
		{1266, "gist_timetz_ops", [6]ids.OID{1552, 1553, 1550, 1555, 1554, 1551}, 16, false, 0},
		{1114, "gist_timestamp_ops", [6]ids.OID{2062, 2063, 2060, 2065, 2064, 2061}, 16, true, 1186},
		{1184, "gist_timestamptz_ops", [6]ids.OID{1322, 1323, 1320, 1325, 1324, 1321}, 16, true, 1186},
		{1186, "gist_interval_ops", [6]ids.OID{1332, 1333, 1330, 1335, 1334, 1331}, 32, true, 1186},
	} {
		if _, ok := before.DefaultOperatorClass(783, witness.input); ok {
			t.Fatal("installation leaked into predecessor", witness.input)
		}
		class, ok := view.DefaultOperatorClass(783, witness.input)
		if !ok || class.Name() != witness.name {
			t.Fatal("missing installed temporal GiST class", witness.input, class)
		}
		b, err := extension.BtreeGiSTClassBindings(view, class)
		if err != nil || b.Search != witness.search || (b.Distance != 0) != witness.distance {
			t.Fatal("wrong installed temporal GiST graph", witness.input, b, err)
		}
		if witness.distance {
			op, ok := view.Operator(ids.ObjectAddress{ClassID: ids.OperatorClassID, ObjectID: b.Distance})
			if !ok || op.Result != witness.distResult {
				t.Fatalf("distance operator %v result=%d want %d", op, op.Result, witness.distResult)
			}
		}
		key := view.MustType(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: class.StorageType})
		array := view.MustType(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(key.Array)})
		if key.SQLType.PostgreSQLTypeLength() != witness.length || array.SQLType.Element() != key.SQLType || array.Extension != key.Extension {
			t.Fatal("wrong current storage and implicit array", key, array)
		}
		var diagnostic *sqlstate.Error
		if _, err := key.SQLType.Input(t.Context(), "opaque", -1); !errors.As(err, &diagnostic) ||
			diagnostic.Code != "0A000" || diagnostic.Message != "cannot accept a value of type "+key.Name() {
			t.Fatal("storage key acquired nonnull public input", err)
		}
		resolved, _ := view.IndexClass(class.Address().ObjectID)
		text, _ := view.LookupType(sqltype.Text)
		if resolved.Accepts(text) {
			t.Fatal("temporal class admitted wrong key type", witness.input)
		}
		if _, err := routine.BindClassSupport(view, resolved); err != nil {
			t.Fatal("common class binding disagrees", witness.input, err)
		}
	}

	// Verify shared procedures between timestamp/timestamptz and time/timetz, and own gbt_intv_decompress.
	tsClass, _ := view.DefaultOperatorClass(783, 1114)
	tstzClass, _ := view.DefaultOperatorClass(783, 1184)
	for _, num := range []int16{2, 4, 5, 6, 7, 9, 11} {
		p1, ok1 := view.FamilySupport(tsClass.Family, 1114, 1114, num)
		p2, ok2 := view.FamilySupport(tstzClass.Family, 1184, 1184, num)
		if !ok1 || !ok2 || p1.Function != p2.Function {
			t.Fatalf("gist_timestamptz_ops support %d did not share gist_timestamp_ops procedure", num)
		}
	}
	timeClass, _ := view.DefaultOperatorClass(783, 1083)
	timetzClass, _ := view.DefaultOperatorClass(783, 1266)
	for _, num := range []int16{2, 4, 5, 6, 7, 11} {
		p1, ok1 := view.FamilySupport(timeClass.Family, 1083, 1083, num)
		p2, ok2 := view.FamilySupport(timetzClass.Family, 1266, 1266, num)
		if !ok1 || !ok2 || p1.Function != p2.Function {
			t.Fatalf("gist_timetz_ops support %d did not share gist_time_ops procedure", num)
		}
	}
	for _, absent := range []int16{8, 9} {
		if _, ok := view.FamilySupport(timetzClass.Family, 1266, 1266, absent); ok {
			t.Fatalf("gist_timetz_ops unexpectedly has support %d", absent)
		}
	}
	intvClass, _ := view.DefaultOperatorClass(783, 1186)
	intvDecomp, ok := view.FamilySupport(intvClass.Family, 1186, 1186, 4)
	if !ok {
		t.Fatal("gist_interval_ops missing support 4")
	}
	intvDecompProc := view.MustProcedure(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: intvDecomp.Function})
	if intvDecompProc.Name() != "gbt_intv_decompress" {
		t.Fatalf("interval support 4 = %q, want gbt_intv_decompress", intvDecompProc.Name())
	}

	// Counterfeit / altered catalog rejection (origin, support owner, distance result type).
	dateClass, _ := view.DefaultOperatorClass(783, 1082)
	dateSupport, _ := view.FamilySupport(dateClass.Family, 1082, 1082, 7)
	dateBind, _ := extension.BtreeGiSTClassBindings(view, dateClass)
	dateDistOp, _ := view.Operator(ids.ObjectAddress{ClassID: ids.OperatorClassID, ObjectID: dateBind.Distance})
	for _, tc := range []struct {
		label      string
		alter      func(*catalog.State) *catalog.OperatorClass
		wantErr    bool
		wantNoDist bool
	}{
		{"without provenance", func(s *catalog.State) *catalog.OperatorClass {
			cp := *dateClass
			cp.Origin = nil
			s.SetDescriptor(cp.Address(), &cp)
			return &cp
		}, true, false},
		{"changed support owner", func(s *catalog.State) *catalog.OperatorClass {
			cp := *dateSupport
			cp.InternalOwner = ids.ObjectAddress{}
			s.SetDescriptor(cp.Address(), &cp)
			return dateClass
		}, true, false},
		{"tampered distance result type", func(s *catalog.State) *catalog.OperatorClass {
			cp := *dateDistOp
			cp.Result = 1082
			s.SetDescriptor(cp.Address(), &cp)
			return dateClass
		}, false, true},
	} {
		t.Run(tc.label, func(t *testing.T) {
			state := catalog.CloneState(view.State())
			changed := tc.alter(state)
			b, err := extension.BtreeGiSTClassBindings(view.WithState(state), changed)
			if tc.wantErr && err == nil {
				t.Fatal("accepted altered temporal graph")
			}
			if tc.wantNoDist && (err != nil || b.Distance != 0) {
				t.Fatalf("tampered distance op: b=%v err=%v, want Distance==0", b, err)
			}
		})
	}
}

func TestBtreeGiSTTemporalReplay(t *testing.T) {
	source := engine.New()
	for _, statement := range []string{
		"CREATE SCHEMA tg_recipe",
		"CREATE EXTENSION btree_gist SCHEMA tg_recipe",
		"CREATE TABLE tg_recipe.keys (d date, tm time, tz timetz, ts timestamp, tstz timestamptz, iv interval)",
		"INSERT INTO tg_recipe.keys VALUES ('2026-01-01','12:00:00','10:00:00+00','2026-01-01 00:00:00','2026-01-01 00:00:00+00','1 day'),(NULL,NULL,NULL,NULL,NULL,NULL)",
		"CREATE INDEX tg_recipe_i ON tg_recipe.keys USING gist(d tg_recipe.gist_date_ops, tm tg_recipe.gist_time_ops, tz tg_recipe.gist_timetz_ops, ts tg_recipe.gist_timestamp_ops, tstz tg_recipe.gist_timestamptz_ops, iv tg_recipe.gist_interval_ops)",
		"ALTER OPERATOR FAMILY tg_recipe.gist_date_ops USING gist RENAME TO opaque_date_family",
		"ALTER OPERATOR CLASS tg_recipe.gist_date_ops USING gist RENAME TO opaque_date_class",
		"ALTER FUNCTION tg_recipe.date_dist(date,date) RENAME TO opaque_date_dist",
		"ALTER FUNCTION tg_recipe.ts_dist(timestamp,timestamp) RENAME TO opaque_ts_dist",
	} {
		enginetest.Run(t, source, statement)
	}
	old := source.CatalogRead()
	oldDate, _ := old.DefaultOperatorClass(783, 1082)
	oldIntv, _ := old.DefaultOperatorClass(783, 1186)
	var dump bytes.Buffer
	if err := engine.Dump(t.Context(), source, &dump); err != nil {
		t.Fatal(err)
	}
	target := engine.New()
	if err := engine.Restore(t.Context(), target, bytes.NewReader(dump.Bytes())); err != nil {
		t.Fatal(err)
	}
	view := target.CatalogRead()
	dateClass, _ := view.DefaultOperatorClass(783, 1082)
	dateBind, err := extension.BtreeGiSTClassBindings(view, dateClass)
	if err != nil || dateBind.Search[2] != 1093 || dateBind.Distance == 0 || dateClass.Name() != "opaque_date_class" ||
		dateClass.Origin.Declaration != oldDate.Origin.Declaration || dateClass.Origin.Installation == oldDate.Origin.Installation {
		t.Fatal("restore did not bind independent date class", dateBind, err)
	}
	if _, err := extension.BtreeGiSTClassBindings(view, oldDate); err == nil {
		t.Fatal("destination admitted source date class generation")
	}
	intvClass, _ := view.DefaultOperatorClass(783, 1186)
	intvKey := view.MustType(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: intvClass.StorageType})
	if intvKey.Name() != "gbtreekey32" || intvKey.SQLType.PostgreSQLTypeLength() != 32 ||
		intvClass.Origin.Installation == oldIntv.Origin.Installation {
		t.Fatal("restore lost gbtreekey32 or independent interval class", intvKey, intvClass)
	}
	dateOp, _ := view.Operator(ids.ObjectAddress{ClassID: ids.OperatorClassID, ObjectID: dateBind.Distance})
	dateProc := view.MustProcedure(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: dateOp.Function})
	if symbol, err := extension.ProcedureSymbol(view, dateProc); err != nil || symbol != "date_dist" || dateProc.Name() != "opaque_date_dist" {
		t.Fatal("replay lost date_dist provenance", symbol, err)
	}
	var found bool
	for _, d := range view.Descriptors() {
		idx, ok := d.(*catalog.Relation)
		if !ok || idx.Name() != "tg_recipe_i" {
			continue
		}
		found = true
		root := target.Storage.IndexRoots[idx.Address()]
		if idx.SQLIndex.Keys[0].Class.OID() != uint32(dateClass.Address().ObjectID) ||
			idx.SQLIndex.Keys[5].Class.OID() != uint32(intvClass.Address().ObjectID) ||
			root == nil || len(root.Entries) != 2 {
			t.Fatal("restore did not rebind temporal index membership", idx, root)
		}
	}
	if !found {
		t.Fatal("restore omitted temporal GiST index")
	}
}
