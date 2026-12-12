package tables_test

import (
	"slices"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/pgcatalog"
)


func TestAttributeStatisticsCatalogPseudoAdmission(t *testing.T){
 e:=engine.New();read:=e.CatalogRead()
 source:=read.MustRelation(ids.ObjectAddress{ClassID:ids.RelationClassID,ObjectID:pgcatalog.StatsOID})
 if err:=core.RelationProvider.Validate(read,source);err!=nil{t.Fatal("released pg_stats descriptor rejected",err)}
 expected:=map[int]string{7:"most_common_vals",9:"histogram_bounds",11:"most_common_elems",14:"range_length_histogram",16:"range_bounds_histogram"}
 for i,column:=range source.Columns{
  name,pseudo:=expected[i]
  if pseudo&&(column.Name!=name||column.Usage.Type.ID()!=2277||!column.Usage.CatalogNullUsage()){t.Fatal("released pseudo result slot",i,column)}
  if !pseudo{
   bad:=*source;bad.Columns=slices.Clone(source.Columns);bad.Columns[i].Usage=source.Columns[7].Usage
   if err:=core.RelationProvider.Validate(read,&bad);err==nil{t.Fatal("ANYARRAY escaped released pg_stats attribute",i)}
  }
 }
 foreign:=engine.New().CatalogRead();anyarray,_:=foreign.LookupType(2277)
 bad:=*source;bad.Columns=slices.Clone(source.Columns);bad.Columns[7].Usage=anyarray.Usage()
 if err:=core.RelationProvider.Validate(read,&bad);err==nil{t.Fatal("foreign pseudo descriptor generation admitted")}
 bad=*source;bad.VirtualView=false
 if err:=core.RelationProvider.Validate(read,&bad);err==nil{t.Fatal("stored pg_stats pseudo columns admitted")}
	// pg_statistic admits ANYARRAY strictly on stavalues1..5 (attnum 27..31) with !VirtualView.
	stat := read.MustRelation(ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: pgcatalog.StatisticOID})
	if err := core.RelationProvider.Validate(read, stat); err != nil {
		t.Fatal("released pg_statistic descriptor rejected", err)
	}
	statPseudo := map[int]string{26: "stavalues1", 27: "stavalues2", 28: "stavalues3", 29: "stavalues4", 30: "stavalues5"}
	for i, column := range stat.Columns {
		name, pseudo := statPseudo[i]
		if pseudo && (column.Name != name || column.Usage.Type.ID() != 2277 || !column.Usage.CatalogNullUsage()) {
			t.Fatal("released pg_statistic pseudo slot", i, column)
		}
		if !pseudo {
			badStat := *stat
			badStat.Columns = slices.Clone(stat.Columns)
			badStat.Columns[i].Usage = stat.Columns[26].Usage
			if err := core.RelationProvider.Validate(read, &badStat); err == nil {
				t.Fatal("ANYARRAY escaped released pg_statistic attribute", i)
			}
		}
	}
	badStat := *stat
	badStat.Columns = slices.Clone(stat.Columns)
	badStat.Columns[26].Usage = anyarray.Usage()
	if err := core.RelationProvider.Validate(read, &badStat); err == nil {
		t.Fatal("foreign pg_statistic pseudo descriptor admitted")
	}
	badStat = *stat
	badStat.VirtualView = true
	if err := core.RelationProvider.Validate(read, &badStat); err == nil {
		t.Fatal("virtual pg_statistic pseudo columns admitted")
	}
	// Existing bounded carriers remain valid under their own independent gates.
	for _, oid := range []ids.OID{pgcatalog.AttributeOID, pgcatalog.StatisticOID, pgcatalog.StatisticExtDataOID} {
		d := read.MustRelation(ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: oid})
		if err := core.RelationProvider.Validate(read, d); err != nil {
			t.Fatal("existing pseudo carrier rejected", oid, err)
		}
	}
}
