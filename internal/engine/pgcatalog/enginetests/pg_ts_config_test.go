package enginetests_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/core/catalogrt"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/sqltype"
)

func TestPGTSConfigCapture(t *testing.T) {
	e := engine.New()
	view := e.CatalogRead()
	address := ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: pgcatalog.TSConfigOID}
	source := view.MustRelation(address)
	produce, ok := pgcatalog.ProducerFor(pgcatalog.TSConfigOID)
	if !ok {
		t.Fatal("missing configuration producer")
	}
	input := pgcatalog.Input{Context: context.Background(), Catalog: view, Source: source, CatalogOwner: view.CatalogOwner(), Runtime: core.NewCatalogRuntime(core.CatalogRuntimeFields{})}
	rows, err := produce(input)
	if err != nil {
		t.Fatal(err)
	}
	assertSeedConfigurations(t, view, source, rows)
	ref := e.Catalog.Domain.Ref(e.Catalog.State.Epoch(), address)
	input.Ref = ref
	captured, err := catalogrt.CaptureRows(input, produce)
	if err != nil || captured == nil || captured.Ref != ref || captured.Anonymous == nil || len(captured.Anonymous) != 30 {
		t.Fatal("configuration capture lost source identity", captured, err)
	}
	assertSeedConfigurations(t, view, source, captured.Anonymous)
	for _, width := range []int{4, 6} {
		invalid := *source
		invalid.Columns = make([]catalog.Column, width)
		copy(invalid.Columns, source.Columns)
		input.Source = &invalid
		if rows, err := produce(input); rows != nil || err == nil {
			t.Fatal("invalid source width admitted", width, rows, err)
		}
	}
	foreign := engine.New().CatalogRead()
	for i, column := range source.Columns {
		invalid := *source
		invalid.Columns = append([]catalog.Column(nil), source.Columns...)
		invalid.Columns[i].Usage.Type, _ = foreign.LookupType(column.Usage.Type.ID())
		input.Source = &invalid
		if rows, err := produce(input); rows != nil || err == nil {
			t.Fatal("foreign source type admitted", i, rows, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	input.Context = ctx
	// Cancellation takes precedence even over a malformed capture shape.
	invalid := *source
	invalid.Columns = nil
	input.Source = &invalid
	if rows, err := produce(input); rows != nil || err != context.Canceled {
		t.Fatal("canceled producer", rows, err)
	}
	if got, err := catalogrt.CaptureRows(input, produce); got != nil || !errors.Is(err, context.Canceled) {
		t.Fatal("canceled capture published source", got, err)
	}
}

func TestPGTSConfigOwnership(t *testing.T) {
	e := engine.New()
	address := ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: pgcatalog.TSConfigOID}
	check := func(view catalog.Read) *catalog.Relation {
		t.Helper()
		relation := view.MustRelation(address)
		if relation.RowType != 10064 || len(relation.Columns) != 5 {
			t.Fatal("native configuration identity/width", relation.RowType, len(relation.Columns))
		}
		row := view.MustType(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: 10064})
		array := view.MustType(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: 10063})
		ownedRow, rowOK := view.LookupType(10064)
		ownedArray, arrayOK := view.LookupArray(ownedRow)
		if !rowOK || !arrayOK || ownedRow != row.SQLType || ownedArray != array.SQLType || row.Array != 10063 || array.SQLType.Element() != row.SQLType || row.OwningRelation != address || array.OwningRelation != address || row.Owner != relation.Owner || array.Owner != relation.Owner {
			t.Fatal("native configuration row/array ownership", row, array)
		}
		for i, column := range relation.Columns {
			id := sqltype.Oid
			if i == 1 {
				id = sqltype.Name
			}
			owned, ok := view.LookupType(id)
			if !ok || owned != column.Usage.Type {
				t.Fatal("foreign configuration attribute", i)
			}
		}
		return relation
	}
	oldView := e.CatalogRead()
	old := check(oldView)
	columns := append([]catalog.Column(nil), old.Columns...)
	oldRow, _ := oldView.LookupType(10064)
	oldArray, _ := oldView.LookupArray(oldRow)
	if err := engine.Reset(context.Background(), e); err != nil {
		t.Fatal(err)
	}
	freshView := e.CatalogRead()
	fresh := check(freshView)
	if old == fresh || old.Columns[0].Usage.Type == fresh.Columns[0].Usage.Type || old.Columns[1].Usage.Type == fresh.Columns[1].Usage.Type {
		t.Fatal("replacement reused configuration descriptors")
	}
	freshRow, _ := freshView.LookupType(10064)
	freshArray, _ := freshView.LookupArray(freshRow)
	if freshRow == oldRow || freshArray == oldArray {
		t.Fatal("replacement reused configuration row/array owner")
	}
	if !reflect.DeepEqual(old.Columns, columns) || oldArray.Element() != oldRow || check(oldView) != old {
		t.Fatal("replacement changed retained configuration descriptors")
	}
	produce, ok := pgcatalog.ProducerFor(pgcatalog.TSConfigOID)
	if !ok {
		t.Fatal("missing configuration producer")
	}
	input := pgcatalog.Input{Context: context.Background(), Catalog: freshView, Source: fresh, CatalogOwner: freshView.CatalogOwner(), Runtime: core.NewCatalogRuntime(core.CatalogRuntimeFields{})}
	rows, err := produce(input)
	if err != nil {
		t.Fatal(err)
	}
	assertSeedConfigurations(t, freshView, fresh, rows)
	input.Source = old
	if rows, err := produce(input); rows != nil || err == nil {
		t.Fatal("old generation configuration source admitted", rows, err)
	}
}

func TestPGTSConfigMapCapture(t *testing.T) {
	e := engine.New()
	view := e.CatalogRead()
	source := view.MustRelation(ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: pgcatalog.TSConfigMapOID})
	produce, ok := pgcatalog.ProducerFor(pgcatalog.TSConfigMapOID)
	if !ok {
		t.Fatal("missing mapping producer")
	}
	input := pgcatalog.Input{Context: context.Background(), Catalog: view, Source: source, CatalogOwner: view.CatalogOwner(), Runtime: core.NewCatalogRuntime(core.CatalogRuntimeFields{})}
	rows, err := produce(input)
	if err != nil || len(rows) != 570 {
		t.Fatal("actual simple and twenty-nine released Snowball configuration mappings", rows, err)
	}
	english := view.NameAddress(ids.NameKey{ClassID: ids.TSConfigurationClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "english"})
	stem := view.NameAddress(ids.NameKey{ClassID: ids.TSDictionaryClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "english_stem"})
	if english.ObjectID == 0 || stem.ObjectID == 0 {
		t.Fatal("missing allocated English identities")
	}
	arabic := view.NameAddress(ids.NameKey{ClassID: ids.TSConfigurationClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "arabic"})
	arabicStem := view.NameAddress(ids.NameKey{ClassID: ids.TSDictionaryClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "arabic_stem"})
	if arabic.ObjectID == 0 || arabicStem.ObjectID == 0 || arabic == english || arabicStem == stem {
		t.Fatal("missing distinct Arabic identities")
	}
	armenian := view.NameAddress(ids.NameKey{ClassID: ids.TSConfigurationClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "armenian"})
	armenianStem := view.NameAddress(ids.NameKey{ClassID: ids.TSDictionaryClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "armenian_stem"})
	if armenian.ObjectID == 0 || armenianStem.ObjectID == 0 || armenian == english || armenian == arabic || armenianStem == stem || armenianStem == arabicStem {
		t.Fatal("missing distinct Armenian identities")
	}
	basque := view.NameAddress(ids.NameKey{ClassID: ids.TSConfigurationClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "basque"})
	basqueStem := view.NameAddress(ids.NameKey{ClassID: ids.TSDictionaryClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "basque_stem"})
	if basque.ObjectID == 0 || basqueStem.ObjectID == 0 || basque.ObjectID == 3748 || basqueStem.ObjectID == 3765 || basque == english || basque == arabic || basque == armenian || basqueStem == stem || basqueStem == arabicStem || basqueStem == armenianStem {
		t.Fatal("missing distinct Basque identities")
	}
	danish := view.NameAddress(ids.NameKey{ClassID: ids.TSConfigurationClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "danish"})
	danishStem := view.NameAddress(ids.NameKey{ClassID: ids.TSDictionaryClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "danish_stem"})
	if danish.ObjectID == 0 || danishStem.ObjectID == 0 || danish.ObjectID == 3748 || danishStem.ObjectID == 3765 || danish == english || danish == arabic || danish == armenian || danish == basque || danishStem == stem || danishStem == arabicStem || danishStem == armenianStem || danishStem == basqueStem {
		t.Fatal("missing distinct Danish identities")
	}
	dutch := view.NameAddress(ids.NameKey{ClassID: ids.TSConfigurationClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "dutch"})
	dutchStem := view.NameAddress(ids.NameKey{ClassID: ids.TSDictionaryClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "dutch_stem"})
	if dutch.ObjectID == 0 || dutchStem.ObjectID == 0 || dutch.ObjectID == 3748 || dutchStem.ObjectID == 3765 || dutch == english || dutch == arabic || dutch == armenian || dutch == basque || dutch == danish || dutchStem == stem || dutchStem == arabicStem || dutchStem == armenianStem || dutchStem == basqueStem || dutchStem == danishStem {
		t.Fatal("missing distinct Dutch identities")
	}
	estonian := view.NameAddress(ids.NameKey{ClassID: ids.TSConfigurationClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "estonian"})
	estonianStem := view.NameAddress(ids.NameKey{ClassID: ids.TSDictionaryClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "estonian_stem"})
	if estonian.ObjectID == 0 || estonianStem.ObjectID == 0 || estonian.ObjectID == 3748 || estonianStem.ObjectID == 3765 || estonian == english || estonian == arabic || estonian == armenian || estonian == basque || estonian == danish || estonian == dutch || estonianStem == stem || estonianStem == arabicStem || estonianStem == armenianStem || estonianStem == basqueStem || estonianStem == danishStem || estonianStem == dutchStem {
		t.Fatal("missing distinct Estonian identities")
	}
	german := view.NameAddress(ids.NameKey{ClassID: ids.TSConfigurationClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "german"})
	germanStem := view.NameAddress(ids.NameKey{ClassID: ids.TSDictionaryClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "german_stem"})
	if german.ObjectID == 0 || germanStem.ObjectID == 0 || german.ObjectID == 3748 || germanStem.ObjectID == 3765 || german == english || german == arabic || german == armenian || german == basque || german == danish || german == dutch || german == estonian || germanStem == stem || germanStem == arabicStem || germanStem == armenianStem || germanStem == basqueStem || germanStem == danishStem || germanStem == dutchStem || germanStem == estonianStem {
		t.Fatal("missing distinct German identities")
	}
	greek := view.NameAddress(ids.NameKey{ClassID: ids.TSConfigurationClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "greek"})
	greekStem := view.NameAddress(ids.NameKey{ClassID: ids.TSDictionaryClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "greek_stem"})
	for _, earlier := range []ids.ObjectAddress{english, arabic, armenian, basque, danish, dutch, estonian, german, {ClassID: ids.TSConfigurationClassID, ObjectID: 3748}} {
		if greek.ObjectID == 0 || greek == earlier {
			t.Fatal("missing distinct Greek configuration", greek)
		}
	}
	for _, earlier := range []ids.ObjectAddress{stem, arabicStem, armenianStem, basqueStem, danishStem, dutchStem, estonianStem, germanStem, {ClassID: ids.TSDictionaryClassID, ObjectID: 3765}} {
		if greekStem.ObjectID == 0 || greekStem == earlier {
			t.Fatal("missing distinct Greek dictionary", greekStem)
		}
	}
	hindi := view.NameAddress(ids.NameKey{ClassID: ids.TSConfigurationClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "hindi"})
	hindiStem := view.NameAddress(ids.NameKey{ClassID: ids.TSDictionaryClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "hindi_stem"})
	for _, earlier := range []ids.ObjectAddress{english, arabic, armenian, basque, danish, dutch, estonian, german, greek, {ClassID: ids.TSConfigurationClassID, ObjectID: 3748}} {
		if hindi.ObjectID == 0 || hindi == earlier {
			t.Fatal("missing distinct Hindi configuration", hindi)
		}
	}
	for _, earlier := range []ids.ObjectAddress{stem, arabicStem, armenianStem, basqueStem, danishStem, dutchStem, estonianStem, germanStem, greekStem, {ClassID: ids.TSDictionaryClassID, ObjectID: 3765}} {
		if hindiStem.ObjectID == 0 || hindiStem == earlier {
			t.Fatal("missing distinct Hindi dictionary", hindiStem)
		}
	}
	hungarian := view.NameAddress(ids.NameKey{ClassID: ids.TSConfigurationClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "hungarian"})
	hungarianStem := view.NameAddress(ids.NameKey{ClassID: ids.TSDictionaryClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "hungarian_stem"})
	for _, earlier := range []ids.ObjectAddress{english, arabic, armenian, basque, danish, dutch, estonian, german, greek, hindi, {ClassID: ids.TSConfigurationClassID, ObjectID: 3748}} {
		if hungarian.ObjectID == 0 || hungarian == earlier {
			t.Fatal("missing distinct Hungarian configuration", hungarian)
		}
	}
	for _, earlier := range []ids.ObjectAddress{stem, arabicStem, armenianStem, basqueStem, danishStem, dutchStem, estonianStem, germanStem, greekStem, hindiStem, {ClassID: ids.TSDictionaryClassID, ObjectID: 3765}} {
		if hungarianStem.ObjectID == 0 || hungarianStem == earlier {
			t.Fatal("missing distinct Hungarian dictionary", hungarianStem)
		}
	}
	irish := view.NameAddress(ids.NameKey{ClassID: ids.TSConfigurationClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "irish"})
	irishStem := view.NameAddress(ids.NameKey{ClassID: ids.TSDictionaryClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "irish_stem"})
	for _, earlier := range []ids.ObjectAddress{english, arabic, armenian, basque, danish, dutch, estonian, german, greek, hindi, hungarian, {ClassID: ids.TSConfigurationClassID, ObjectID: 3748}} {
		if irish.ObjectID == 0 || irish == earlier {
			t.Fatal("missing distinct Irish configuration", irish)
		}
	}
	for _, earlier := range []ids.ObjectAddress{stem, arabicStem, armenianStem, basqueStem, danishStem, dutchStem, estonianStem, germanStem, greekStem, hindiStem, hungarianStem, {ClassID: ids.TSDictionaryClassID, ObjectID: 3765}} {
		if irishStem.ObjectID == 0 || irishStem == earlier {
			t.Fatal("missing distinct Irish dictionary", irishStem)
		}
	}
	italian := view.NameAddress(ids.NameKey{ClassID: ids.TSConfigurationClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "italian"})
	italianStem := view.NameAddress(ids.NameKey{ClassID: ids.TSDictionaryClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "italian_stem"})
	for _, earlier := range []ids.ObjectAddress{english, arabic, armenian, basque, danish, dutch, estonian, german, greek, hindi, hungarian, irish, {ClassID: ids.TSConfigurationClassID, ObjectID: 3748}} {
		if italian.ObjectID == 0 || italian == earlier {
			t.Fatal("missing distinct Italian configuration", italian)
		}
	}
	for _, earlier := range []ids.ObjectAddress{stem, arabicStem, armenianStem, basqueStem, danishStem, dutchStem, estonianStem, germanStem, greekStem, hindiStem, hungarianStem, irishStem, {ClassID: ids.TSDictionaryClassID, ObjectID: 3765}} {
		if italianStem.ObjectID == 0 || italianStem == earlier {
			t.Fatal("missing distinct Italian dictionary", italianStem)
		}
	}
	lithuanian := view.NameAddress(ids.NameKey{ClassID: ids.TSConfigurationClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "lithuanian"})
	lithuanianStem := view.NameAddress(ids.NameKey{ClassID: ids.TSDictionaryClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "lithuanian_stem"})
	for _, earlier := range []ids.ObjectAddress{english, arabic, armenian, basque, danish, dutch, estonian, german, greek, hindi, hungarian, irish, italian, {ClassID: ids.TSConfigurationClassID, ObjectID: 3748}} {
		if lithuanian.ObjectID == 0 || lithuanian == earlier {
			t.Fatal("missing distinct Lithuanian configuration", lithuanian)
		}
	}
	for _, earlier := range []ids.ObjectAddress{stem, arabicStem, armenianStem, basqueStem, danishStem, dutchStem, estonianStem, germanStem, greekStem, hindiStem, hungarianStem, irishStem, italianStem, {ClassID: ids.TSDictionaryClassID, ObjectID: 3765}} {
		if lithuanianStem.ObjectID == 0 || lithuanianStem == earlier {
			t.Fatal("missing distinct Lithuanian dictionary", lithuanianStem)
		}
	}
	norwegian := view.NameAddress(ids.NameKey{ClassID: ids.TSConfigurationClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "norwegian"})
	norwegianStem := view.NameAddress(ids.NameKey{ClassID: ids.TSDictionaryClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "norwegian_stem"})
	for _, earlier := range []ids.ObjectAddress{english, arabic, armenian, basque, danish, dutch, estonian, german, greek, hindi, hungarian, irish, italian, lithuanian, {ClassID: ids.TSConfigurationClassID, ObjectID: 3748}} {
		if norwegian.ObjectID == 0 || norwegian == earlier {
			t.Fatal("missing distinct Norwegian configuration", norwegian)
		}
	}
	for _, earlier := range []ids.ObjectAddress{stem, arabicStem, armenianStem, basqueStem, danishStem, dutchStem, estonianStem, germanStem, greekStem, hindiStem, hungarianStem, irishStem, italianStem, lithuanianStem, {ClassID: ids.TSDictionaryClassID, ObjectID: 3765}} {
		if norwegianStem.ObjectID == 0 || norwegianStem == earlier {
			t.Fatal("missing distinct Norwegian dictionary", norwegianStem)
		}
	}
	portuguese := view.NameAddress(ids.NameKey{ClassID: ids.TSConfigurationClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "portuguese"})
	portugueseStem := view.NameAddress(ids.NameKey{ClassID: ids.TSDictionaryClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "portuguese_stem"})
	for _, earlier := range []ids.ObjectAddress{english, arabic, armenian, basque, danish, dutch, estonian, german, greek, hindi, hungarian, irish, italian, lithuanian, norwegian, {ClassID: ids.TSConfigurationClassID, ObjectID: 3748}} {
		if portuguese.ClassID != ids.TSConfigurationClassID || portuguese.ObjectID == 0 || portuguese == earlier {
			t.Fatal("missing distinct Portuguese configuration", portuguese)
		}
	}
	for _, earlier := range []ids.ObjectAddress{stem, arabicStem, armenianStem, basqueStem, danishStem, dutchStem, estonianStem, germanStem, greekStem, hindiStem, hungarianStem, irishStem, italianStem, lithuanianStem, norwegianStem, {ClassID: ids.TSDictionaryClassID, ObjectID: 3765}} {
		if portugueseStem.ClassID != ids.TSDictionaryClassID || portugueseStem.ObjectID == 0 || portugueseStem == earlier {
			t.Fatal("missing distinct Portuguese dictionary", portugueseStem)
		}
	}
	yiddish := view.NameAddress(ids.NameKey{ClassID: ids.TSConfigurationClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "yiddish"})
	yiddishStem := view.NameAddress(ids.NameKey{ClassID: ids.TSDictionaryClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "yiddish_stem"})
	for _, earlier := range []ids.ObjectAddress{english, arabic, armenian, basque, danish, dutch, estonian, german, greek, hindi, hungarian, irish, italian, lithuanian, norwegian, portuguese, {ClassID: ids.TSConfigurationClassID, ObjectID: 3748}} {
		if yiddish.ClassID != ids.TSConfigurationClassID || yiddish.ObjectID == 0 || yiddish == earlier {
			t.Fatal("missing distinct Yiddish configuration", yiddish)
		}
	}
	for _, earlier := range []ids.ObjectAddress{stem, arabicStem, armenianStem, basqueStem, danishStem, dutchStem, estonianStem, germanStem, greekStem, hindiStem, hungarianStem, irishStem, italianStem, lithuanianStem, norwegianStem, portugueseStem, {ClassID: ids.TSDictionaryClassID, ObjectID: 3765}} {
		if yiddishStem.ClassID != ids.TSDictionaryClassID || yiddishStem.ObjectID == 0 || yiddishStem == earlier {
			t.Fatal("missing distinct Yiddish dictionary", yiddishStem)
		}
	}
	indonesian := view.NameAddress(ids.NameKey{ClassID: ids.TSConfigurationClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "indonesian"})
	indonesianStem := view.NameAddress(ids.NameKey{ClassID: ids.TSDictionaryClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "indonesian_stem"})
	for _, earlier := range []ids.ObjectAddress{english, arabic, armenian, basque, danish, dutch, estonian, german, greek, hindi, hungarian, irish, italian, lithuanian, norwegian, portuguese, yiddish, {ClassID: ids.TSConfigurationClassID, ObjectID: 3748}} {
		if indonesian.ObjectID == 0 || indonesian == earlier {
			t.Fatal("missing distinct Indonesian configuration", indonesian)
		}
	}
	for _, earlier := range []ids.ObjectAddress{stem, arabicStem, armenianStem, basqueStem, danishStem, dutchStem, estonianStem, germanStem, greekStem, hindiStem, hungarianStem, irishStem, italianStem, lithuanianStem, norwegianStem, portugueseStem, yiddishStem, {ClassID: ids.TSDictionaryClassID, ObjectID: 3765}} {
		if indonesianStem.ObjectID == 0 || indonesianStem == earlier {
			t.Fatal("missing distinct Indonesian dictionary", indonesianStem)
		}
	}
	nepali := view.NameAddress(ids.NameKey{ClassID: ids.TSConfigurationClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "nepali"})
	nepaliStem := view.NameAddress(ids.NameKey{ClassID: ids.TSDictionaryClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "nepali_stem"})
	for _, earlier := range []ids.ObjectAddress{english, arabic, armenian, basque, danish, dutch, estonian, german, greek, hindi, hungarian, irish, italian, lithuanian, norwegian, portuguese, yiddish, indonesian, {ClassID: ids.TSConfigurationClassID, ObjectID: 3748}} {
		if nepali.ObjectID == 0 || nepali == earlier {
			t.Fatal("missing distinct Nepali configuration", nepali)
		}
	}
	for _, earlier := range []ids.ObjectAddress{stem, arabicStem, armenianStem, basqueStem, danishStem, dutchStem, estonianStem, germanStem, greekStem, hindiStem, hungarianStem, irishStem, italianStem, lithuanianStem, norwegianStem, portugueseStem, yiddishStem, indonesianStem, {ClassID: ids.TSDictionaryClassID, ObjectID: 3765}} {
		if nepaliStem.ObjectID == 0 || nepaliStem == earlier {
			t.Fatal("missing distinct Nepali dictionary", nepaliStem)
		}
	}
	romanian := view.NameAddress(ids.NameKey{ClassID: ids.TSConfigurationClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "romanian"})
	romanianStem := view.NameAddress(ids.NameKey{ClassID: ids.TSDictionaryClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "romanian_stem"})
	for _, earlier := range []ids.ObjectAddress{english, arabic, armenian, basque, danish, dutch, estonian, german, greek, hindi, hungarian, irish, italian, lithuanian, norwegian, portuguese, yiddish, indonesian, nepali, {ClassID: ids.TSConfigurationClassID, ObjectID: 3748}} {
		if romanian.ClassID != ids.TSConfigurationClassID || romanian.ObjectID == 0 || romanian == earlier {
			t.Fatal("missing distinct Romanian configuration", romanian)
		}
	}
	for _, earlier := range []ids.ObjectAddress{stem, arabicStem, armenianStem, basqueStem, danishStem, dutchStem, estonianStem, germanStem, greekStem, hindiStem, hungarianStem, irishStem, italianStem, lithuanianStem, norwegianStem, portugueseStem, yiddishStem, indonesianStem, nepaliStem, {ClassID: ids.TSDictionaryClassID, ObjectID: 3765}} {
		if romanianStem.ClassID != ids.TSDictionaryClassID || romanianStem.ObjectID == 0 || romanianStem == earlier {
			t.Fatal("missing distinct Romanian dictionary", romanianStem)
		}
	}
	spanish := view.NameAddress(ids.NameKey{ClassID: ids.TSConfigurationClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "spanish"})
	spanishStem := view.NameAddress(ids.NameKey{ClassID: ids.TSDictionaryClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "spanish_stem"})
	for _, earlier := range []ids.ObjectAddress{english, arabic, armenian, basque, danish, dutch, estonian, german, greek, hindi, hungarian, irish, italian, lithuanian, norwegian, portuguese, yiddish, indonesian, nepali, romanian, {ClassID: ids.TSConfigurationClassID, ObjectID: 3748}} {
		if spanish.ClassID != ids.TSConfigurationClassID || spanish.ObjectID == 0 || spanish == earlier {
			t.Fatal("missing distinct Spanish configuration", spanish)
		}
	}
	for _, earlier := range []ids.ObjectAddress{stem, arabicStem, armenianStem, basqueStem, danishStem, dutchStem, estonianStem, germanStem, greekStem, hindiStem, hungarianStem, irishStem, italianStem, lithuanianStem, norwegianStem, portugueseStem, yiddishStem, indonesianStem, nepaliStem, romanianStem, {ClassID: ids.TSDictionaryClassID, ObjectID: 3765}} {
		if spanishStem.ClassID != ids.TSDictionaryClassID || spanishStem.ObjectID == 0 || spanishStem == earlier {
			t.Fatal("missing distinct Spanish dictionary", spanishStem)
		}
	}
	swedish := view.NameAddress(ids.NameKey{ClassID: ids.TSConfigurationClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "swedish"})
	swedishStem := view.NameAddress(ids.NameKey{ClassID: ids.TSDictionaryClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "swedish_stem"})
	for _, earlier := range []ids.ObjectAddress{english, arabic, armenian, basque, danish, dutch, estonian, german, greek, hindi, hungarian, irish, italian, lithuanian, norwegian, portuguese, yiddish, indonesian, nepali, romanian, spanish, {ClassID: ids.TSConfigurationClassID, ObjectID: 3748}} {
		if swedish.ClassID != ids.TSConfigurationClassID || swedish.ObjectID == 0 || swedish == earlier {
			t.Fatal("missing distinct Swedish configuration", swedish)
		}
	}
	for _, earlier := range []ids.ObjectAddress{stem, arabicStem, armenianStem, basqueStem, danishStem, dutchStem, estonianStem, germanStem, greekStem, hindiStem, hungarianStem, irishStem, italianStem, lithuanianStem, norwegianStem, portugueseStem, yiddishStem, indonesianStem, nepaliStem, romanianStem, spanishStem, {ClassID: ids.TSDictionaryClassID, ObjectID: 3765}} {
		if swedishStem.ClassID != ids.TSDictionaryClassID || swedishStem.ObjectID == 0 || swedishStem == earlier {
			t.Fatal("missing distinct Swedish dictionary", swedishStem)
		}
	}
	tamil := view.NameAddress(ids.NameKey{ClassID: ids.TSConfigurationClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "tamil"})
	tamilStem := view.NameAddress(ids.NameKey{ClassID: ids.TSDictionaryClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "tamil_stem"})
	for _, earlier := range []ids.ObjectAddress{english, arabic, armenian, basque, danish, dutch, estonian, german, greek, hindi, hungarian, irish, italian, lithuanian, norwegian, portuguese, yiddish, indonesian, nepali, romanian, spanish, swedish, {ClassID: ids.TSConfigurationClassID, ObjectID: 3748}} {
		if tamil.ClassID != ids.TSConfigurationClassID || tamil.ObjectID == 0 || tamil == earlier {
			t.Fatal("missing distinct Tamil configuration", tamil)
		}
	}
	for _, earlier := range []ids.ObjectAddress{stem, arabicStem, armenianStem, basqueStem, danishStem, dutchStem, estonianStem, germanStem, greekStem, hindiStem, hungarianStem, irishStem, italianStem, lithuanianStem, norwegianStem, portugueseStem, yiddishStem, indonesianStem, nepaliStem, romanianStem, spanishStem, swedishStem, {ClassID: ids.TSDictionaryClassID, ObjectID: 3765}} {
		if tamilStem.ClassID != ids.TSDictionaryClassID || tamilStem.ObjectID == 0 || tamilStem == earlier {
			t.Fatal("missing distinct Tamil dictionary", tamilStem)
		}
	}
	turkish := view.NameAddress(ids.NameKey{ClassID: ids.TSConfigurationClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "turkish"})
	turkishStem := view.NameAddress(ids.NameKey{ClassID: ids.TSDictionaryClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "turkish_stem"})
	for _, earlier := range []ids.ObjectAddress{english, arabic, armenian, basque, danish, dutch, estonian, german, greek, hindi, hungarian, irish, italian, lithuanian, norwegian, portuguese, yiddish, indonesian, nepali, romanian, spanish, swedish, tamil, {ClassID: ids.TSConfigurationClassID, ObjectID: 3748}} {
		if turkish.ClassID != ids.TSConfigurationClassID || turkish.ObjectID == 0 || turkish == earlier {
			t.Fatal("missing distinct Turkish configuration", turkish)
		}
	}
	for _, earlier := range []ids.ObjectAddress{stem, arabicStem, armenianStem, basqueStem, danishStem, dutchStem, estonianStem, germanStem, greekStem, hindiStem, hungarianStem, irishStem, italianStem, lithuanianStem, norwegianStem, portugueseStem, yiddishStem, indonesianStem, nepaliStem, romanianStem, spanishStem, swedishStem, tamilStem, {ClassID: ids.TSDictionaryClassID, ObjectID: 3765}} {
		if turkishStem.ClassID != ids.TSDictionaryClassID || turkishStem.ObjectID == 0 || turkishStem == earlier {
			t.Fatal("missing distinct Turkish dictionary", turkishStem)
		}
	}
	serbian := view.NameAddress(ids.NameKey{ClassID: ids.TSConfigurationClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "serbian"})
	serbianStem := view.NameAddress(ids.NameKey{ClassID: ids.TSDictionaryClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "serbian_stem"})
	for _, earlier := range []ids.ObjectAddress{english, arabic, armenian, basque, danish, dutch, estonian, german, greek, hindi, hungarian, irish, italian, lithuanian, norwegian, portuguese, yiddish, indonesian, nepali, romanian, spanish, swedish, tamil, turkish, {ClassID: ids.TSConfigurationClassID, ObjectID: 3748}} {
		if serbian.ClassID != ids.TSConfigurationClassID || serbian.ObjectID == 0 || serbian == earlier {
			t.Fatal("missing distinct Serbian configuration", serbian)
		}
	}
	for _, earlier := range []ids.ObjectAddress{stem, arabicStem, armenianStem, basqueStem, danishStem, dutchStem, estonianStem, germanStem, greekStem, hindiStem, hungarianStem, irishStem, italianStem, lithuanianStem, norwegianStem, portugueseStem, yiddishStem, indonesianStem, nepaliStem, romanianStem, spanishStem, swedishStem, tamilStem, turkishStem, {ClassID: ids.TSDictionaryClassID, ObjectID: 3765}} {
		if serbianStem.ClassID != ids.TSDictionaryClassID || serbianStem.ObjectID == 0 || serbianStem == earlier {
			t.Fatal("missing distinct Serbian dictionary", serbianStem)
		}
	}
	finnish := view.NameAddress(ids.NameKey{ClassID: ids.TSConfigurationClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "finnish"})
	finnishStem := view.NameAddress(ids.NameKey{ClassID: ids.TSDictionaryClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "finnish_stem"})
	if finnish.ObjectID == 0 || finnishStem.ObjectID == 0 {
		t.Fatal("missing Finnish identities")
	}
	for _, a := range []ids.ObjectAddress{english, arabic, armenian, basque, danish, dutch, estonian, german, greek, hindi, hungarian, irish, italian, lithuanian, norwegian, portuguese, yiddish, indonesian, nepali, romanian, spanish, swedish, tamil, turkish, serbian, {ClassID: ids.TSConfigurationClassID, ObjectID: 3748}} {
		if finnish == a {
			t.Fatal("Finnish configuration identity collision")
		}
	}
	for _, a := range []ids.ObjectAddress{stem, arabicStem, armenianStem, basqueStem, danishStem, dutchStem, estonianStem, germanStem, greekStem, hindiStem, hungarianStem, irishStem, italianStem, lithuanianStem, norwegianStem, portugueseStem, yiddishStem, indonesianStem, nepaliStem, romanianStem, spanishStem, swedishStem, tamilStem, turkishStem, serbianStem, {ClassID: ids.TSDictionaryClassID, ObjectID: 3765}} {
		if finnishStem == a {
			t.Fatal("Finnish dictionary identity collision")
		}
	}
	catalan := view.NameAddress(ids.NameKey{ClassID: ids.TSConfigurationClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "catalan"})
	catalanStem := view.NameAddress(ids.NameKey{ClassID: ids.TSDictionaryClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "catalan_stem"})
	if catalan.ObjectID == 0 || catalanStem.ObjectID == 0 || catalan.ObjectID == 3748 || catalanStem.ObjectID == 3765 || catalan == english || catalan == arabic || catalan == armenian || catalan == basque || catalan == finnish || catalanStem == stem || catalanStem == arabicStem || catalanStem == armenianStem || catalanStem == basqueStem || catalanStem == finnishStem {
		t.Fatal("missing distinct Catalan identities")
	}
	french := view.NameAddress(ids.NameKey{ClassID: ids.TSConfigurationClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "french"})
	frenchStem := view.NameAddress(ids.NameKey{ClassID: ids.TSDictionaryClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "french_stem"})
	if french.ObjectID == 0 || frenchStem.ObjectID == 0 || french.ObjectID == 3748 || frenchStem.ObjectID == 3765 || french == english || french == arabic || french == armenian || french == basque || french == danish || french == dutch || french == estonian || frenchStem == stem || frenchStem == arabicStem || frenchStem == armenianStem || frenchStem == basqueStem || frenchStem == danishStem || frenchStem == dutchStem || frenchStem == estonianStem || french == german || frenchStem == germanStem || french == greek || frenchStem == greekStem || french == hindi || frenchStem == hindiStem || french == hungarian || frenchStem == hungarianStem || french == irish || frenchStem == irishStem || french == italian || frenchStem == italianStem || french == lithuanian || frenchStem == lithuanianStem || french == norwegian || frenchStem == norwegianStem || french == portuguese || frenchStem == portugueseStem || french == yiddish || frenchStem == yiddishStem || french == indonesian || frenchStem == indonesianStem || french == nepali || frenchStem == nepaliStem || french == romanian || frenchStem == romanianStem || french == spanish || frenchStem == spanishStem || french == swedish || frenchStem == swedishStem || french == tamil || frenchStem == tamilStem || french == turkish || frenchStem == turkishStem || french == serbian || frenchStem == serbianStem || french == finnish || frenchStem == finnishStem || french == catalan || frenchStem == catalanStem {
		t.Fatal("missing distinct French identities")
	}
	russian := view.NameAddress(ids.NameKey{ClassID: ids.TSConfigurationClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "russian"})
	russianStem := view.NameAddress(ids.NameKey{ClassID: ids.TSDictionaryClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}, Name: "russian_stem"})
	for _, earlier := range []ids.ObjectAddress{english, arabic, armenian, basque, danish, dutch, estonian, german, greek, hindi, hungarian, irish, italian, lithuanian, norwegian, portuguese, yiddish, indonesian, nepali, romanian, spanish, swedish, tamil, turkish, serbian, finnish, catalan, french, {ClassID: ids.TSConfigurationClassID, ObjectID: 3748}} {
		if russian.ClassID != ids.TSConfigurationClassID || russian.ObjectID == 0 || russian == earlier {
			t.Fatal("missing distinct Russian configuration", russian)
		}
	}
	for _, earlier := range []ids.ObjectAddress{stem, arabicStem, armenianStem, basqueStem, danishStem, dutchStem, estonianStem, germanStem, greekStem, hindiStem, hungarianStem, irishStem, italianStem, lithuanianStem, norwegianStem, portugueseStem, yiddishStem, indonesianStem, nepaliStem, romanianStem, spanishStem, swedishStem, tamilStem, turkishStem, serbianStem, finnishStem, catalanStem, frenchStem, {ClassID: ids.TSDictionaryClassID, ObjectID: 3765}} {
		if russianStem.ClassID != ids.TSDictionaryClassID || russianStem.ObjectID == 0 || russianStem == earlier {
			t.Fatal("missing distinct Russian dictionary", russianStem)
		}
	}
	tokens := map[[2]int64]bool{}
	for _, row := range rows {
		if len(row) != 4 {
			t.Fatal("mapping shape", row)
		}
		values := [4]int64{}
		for i, v := range row {
			if v.IsNull() || v.Type() != source.Columns[i].Usage.Type {
				t.Fatal("mapping cell lost source-owned type", i, v)
			}
			if i == 0 || i == 3 {
				oid, failure := v.OID()
				err = failure
				values[i] = int64(oid)
			} else {
				values[i], err = v.Integer()
			}
			if err != nil {
				t.Fatal(err)
			}
		}
		key := [2]int64{values[0], values[1]}
		wantDictionary := int64(3765)
		if values[0] == int64(english.ObjectID) {
			switch values[1] {
			case 1, 2, 10, 11, 16, 17:
				wantDictionary = int64(stem.ObjectID)
			}
		} else if values[0] == int64(arabic.ObjectID) {
			switch values[1] {
			case 1, 2, 10, 11, 16, 17:
				wantDictionary = int64(arabicStem.ObjectID)
			}
		} else if values[0] == int64(armenian.ObjectID) {
			switch values[1] {
			case 1, 2, 10, 11, 16, 17:
				wantDictionary = int64(armenianStem.ObjectID)
			}
		} else if values[0] == int64(basque.ObjectID) {
			switch values[1] {
			case 1, 2, 10, 11, 16, 17:
				wantDictionary = int64(basqueStem.ObjectID)
			}
		} else if values[0] == int64(danish.ObjectID) {
			switch values[1] {
			case 1, 2, 10, 11, 16, 17:
				wantDictionary = int64(danishStem.ObjectID)
			}
		} else if values[0] == int64(dutch.ObjectID) {
			switch values[1] {
			case 1, 2, 10, 11, 16, 17:
				wantDictionary = int64(dutchStem.ObjectID)
			}
		} else if values[0] == int64(estonian.ObjectID) {
			switch values[1] {
			case 1, 2, 10, 11, 16, 17:
				wantDictionary = int64(estonianStem.ObjectID)
			}
		} else if values[0] == int64(german.ObjectID) {
			switch values[1] {
			case 1, 2, 10, 11, 16, 17:
				wantDictionary = int64(germanStem.ObjectID)
			}
		} else if values[0] == int64(greek.ObjectID) {
			switch values[1] {
			case 1, 2, 10, 11, 16, 17:
				wantDictionary = int64(greekStem.ObjectID)
			}
		} else if values[0] == int64(hindi.ObjectID) {
			switch values[1] {
			case 1, 11, 16:
				wantDictionary = int64(stem.ObjectID)
			case 2, 10, 17:
				wantDictionary = int64(hindiStem.ObjectID)
			}
		} else if values[0] == int64(hungarian.ObjectID) {
			switch values[1] {
			case 1, 2, 10, 11, 16, 17:
				wantDictionary = int64(hungarianStem.ObjectID)
			}
		} else if values[0] == int64(irish.ObjectID) {
			switch values[1] {
			case 1, 2, 10, 11, 16, 17:
				wantDictionary = int64(irishStem.ObjectID)
			}
		} else if values[0] == int64(italian.ObjectID) {
			switch values[1] {
			case 1, 2, 10, 11, 16, 17:
				wantDictionary = int64(italianStem.ObjectID)
			}
		} else if values[0] == int64(lithuanian.ObjectID) {
			switch values[1] {
			case 1, 2, 10, 11, 16, 17:
				wantDictionary = int64(lithuanianStem.ObjectID)
			}
		} else if values[0] == int64(norwegian.ObjectID) {
			switch values[1] {
			case 1, 2, 10, 11, 16, 17:
				wantDictionary = int64(norwegianStem.ObjectID)
			}
		} else if values[0] == int64(portuguese.ObjectID) {
			switch values[1] {
			case 1, 2, 10, 11, 16, 17:
				wantDictionary = int64(portugueseStem.ObjectID)
			}
		} else if values[0] == int64(yiddish.ObjectID) {
			switch values[1] {
			case 1, 2, 10, 11, 16, 17:
				wantDictionary = int64(yiddishStem.ObjectID)
			}
		} else if values[0] == int64(indonesian.ObjectID) {
			switch values[1] {
			case 1, 2, 10, 11, 16, 17:
				wantDictionary = int64(indonesianStem.ObjectID)
			}
		} else if values[0] == int64(nepali.ObjectID) {
			switch values[1] {
			case 1, 2, 10, 11, 16, 17:
				wantDictionary = int64(nepaliStem.ObjectID)
			}
		} else if values[0] == int64(romanian.ObjectID) {
			switch values[1] {
			case 1, 2, 10, 11, 16, 17:
				wantDictionary = int64(romanianStem.ObjectID)
			}
		} else if values[0] == int64(spanish.ObjectID) {
			switch values[1] {
			case 1, 2, 10, 11, 16, 17:
				wantDictionary = int64(spanishStem.ObjectID)
			}
		} else if values[0] == int64(swedish.ObjectID) {
			switch values[1] {
			case 1, 2, 10, 11, 16, 17:
				wantDictionary = int64(swedishStem.ObjectID)
			}
		} else if values[0] == int64(tamil.ObjectID) {
			switch values[1] {
			case 1, 2, 10, 11, 16, 17:
				wantDictionary = int64(tamilStem.ObjectID)
			}
		} else if values[0] == int64(turkish.ObjectID) {
			switch values[1] {
			case 1, 2, 10, 11, 16, 17:
				wantDictionary = int64(turkishStem.ObjectID)
			}
		} else if values[0] == int64(serbian.ObjectID) {
			switch values[1] {
			case 1, 2, 10, 11, 16, 17:
				wantDictionary = int64(serbianStem.ObjectID)
			}
		} else if values[0] == int64(finnish.ObjectID) {
			switch values[1] {
			case 1, 2, 10, 11, 16, 17:
				wantDictionary = int64(finnishStem.ObjectID)
			}
		} else if values[0] == int64(catalan.ObjectID) {
			switch values[1] {
			case 1, 2, 10, 11, 16, 17:
				wantDictionary = int64(catalanStem.ObjectID)
			}
		} else if values[0] == int64(french.ObjectID) {
			switch values[1] {
			case 1, 2, 10, 11, 16, 17:
				wantDictionary = int64(frenchStem.ObjectID)
			}
		} else if values[0] == int64(russian.ObjectID) {
			switch values[1] {
			case 1, 11, 16:
				wantDictionary = int64(stem.ObjectID)
			case 2, 10, 17:
				wantDictionary = int64(russianStem.ObjectID)
			}
		} else if values[0] != 3748 {
			t.Fatal("unexpected configuration mapping", values)
		}
		if values[2] != 1 || values[3] != wantDictionary || tokens[key] {
			t.Fatal("mapping identity/sequence/dictionary", values)
		}
		tokens[key] = true
	}
	for _, config := range []int64{3748, int64(english.ObjectID), int64(arabic.ObjectID), int64(armenian.ObjectID), int64(basque.ObjectID), int64(danish.ObjectID), int64(dutch.ObjectID), int64(estonian.ObjectID), int64(german.ObjectID), int64(greek.ObjectID), int64(hindi.ObjectID), int64(hungarian.ObjectID), int64(irish.ObjectID), int64(italian.ObjectID), int64(lithuanian.ObjectID), int64(norwegian.ObjectID), int64(portuguese.ObjectID), int64(yiddish.ObjectID), int64(indonesian.ObjectID), int64(nepali.ObjectID), int64(romanian.ObjectID), int64(spanish.ObjectID), int64(swedish.ObjectID), int64(tamil.ObjectID), int64(turkish.ObjectID), int64(serbian.ObjectID), int64(finnish.ObjectID), int64(catalan.ObjectID), int64(french.ObjectID), int64(russian.ObjectID)} {
		for _, token := range []int64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 15, 16, 17, 18, 19, 20, 21, 22} {
			if !tokens[[2]int64{config, token}] {
				t.Fatal("missing stock token", config, token)
			}
		}
	}
	retained := make([][]sqltype.Value, len(rows))
	for i := range rows {
		retained[i] = append([]sqltype.Value(nil), rows[i]...)
	}
	address := source.Address()
	input.Ref = e.Catalog.Domain.Ref(e.Catalog.State.Epoch(), address)
	captured, err := catalogrt.CaptureRows(input, produce)
	if err != nil || captured == nil || captured.Ref != input.Ref || captured.Anonymous == nil || !reflect.DeepEqual(captured.Anonymous, rows) {
		t.Fatal("mapping capture lost source identity/rows", captured, err)
	}
	next := *view.MustTSConfiguration(ids.ObjectAddress{ClassID: ids.TSConfigurationClassID, ObjectID: 3748})
	next.Mappings = nil
	next.ObjectRevision++
	state := catalog.CloneState(view.State())
	state.SetDescriptor(next.Address(), &next)
	nextEnglish := *view.MustTSConfiguration(english)
	nextEnglish.Mappings = nil
	nextEnglish.ObjectRevision++
	state.SetDescriptor(english, &nextEnglish)
	nextArabic := *view.MustTSConfiguration(arabic)
	nextArabic.Mappings = nil
	nextArabic.ObjectRevision++
	state.SetDescriptor(arabic, &nextArabic)
	nextArmenian := *view.MustTSConfiguration(armenian)
	nextArmenian.Mappings = nil
	nextArmenian.ObjectRevision++
	state.SetDescriptor(armenian, &nextArmenian)
	nextBasque := *view.MustTSConfiguration(basque)
	nextBasque.Mappings = nil
	nextBasque.ObjectRevision++
	state.SetDescriptor(basque, &nextBasque)
	nextDanish := *view.MustTSConfiguration(danish)
	nextDanish.Mappings = nil
	nextDanish.ObjectRevision++
	state.SetDescriptor(danish, &nextDanish)
	nextDutch := *view.MustTSConfiguration(dutch)
	nextDutch.Mappings = nil
	nextDutch.ObjectRevision++
	state.SetDescriptor(dutch, &nextDutch)
	nextEstonian := *view.MustTSConfiguration(estonian)
	nextEstonian.Mappings = nil
	nextEstonian.ObjectRevision++
	state.SetDescriptor(estonian, &nextEstonian)
	nextGerman := *view.MustTSConfiguration(german)
	nextGerman.Mappings = nil
	nextGerman.ObjectRevision++
	state.SetDescriptor(german, &nextGerman)
	nextGreek := *view.MustTSConfiguration(greek)
	nextGreek.Mappings = nil
	nextGreek.ObjectRevision++
	state.SetDescriptor(greek, &nextGreek)
	nextHindi := *view.MustTSConfiguration(hindi)
	nextHindi.Mappings = nil
	nextHindi.ObjectRevision++
	state.SetDescriptor(hindi, &nextHindi)
	nextHungarian := *view.MustTSConfiguration(hungarian)
	nextHungarian.Mappings = nil
	nextHungarian.ObjectRevision++
	state.SetDescriptor(hungarian, &nextHungarian)
	nextIrish := *view.MustTSConfiguration(irish)
	nextIrish.Mappings = nil
	nextIrish.ObjectRevision++
	state.SetDescriptor(irish, &nextIrish)
	nextItalian := *view.MustTSConfiguration(italian)
	nextItalian.Mappings = nil
	nextItalian.ObjectRevision++
	state.SetDescriptor(italian, &nextItalian)
	nextLithuanian := *view.MustTSConfiguration(lithuanian)
	nextLithuanian.Mappings = nil
	nextLithuanian.ObjectRevision++
	state.SetDescriptor(lithuanian, &nextLithuanian)
	nextNorwegian := *view.MustTSConfiguration(norwegian)
	nextNorwegian.Mappings = nil
	nextNorwegian.ObjectRevision++
	state.SetDescriptor(norwegian, &nextNorwegian)
	nextPortuguese := *view.MustTSConfiguration(portuguese)
	nextPortuguese.Mappings = nil
	nextPortuguese.ObjectRevision++
	state.SetDescriptor(portuguese, &nextPortuguese)
	nextYiddish := *view.MustTSConfiguration(yiddish)
	nextYiddish.Mappings = nil
	nextYiddish.ObjectRevision++
	state.SetDescriptor(yiddish, &nextYiddish)
	nextIndonesian := *view.MustTSConfiguration(indonesian)
	nextIndonesian.Mappings = nil
	nextIndonesian.ObjectRevision++
	state.SetDescriptor(indonesian, &nextIndonesian)
	nextNepali := *view.MustTSConfiguration(nepali)
	nextNepali.Mappings = nil
	nextNepali.ObjectRevision++
	state.SetDescriptor(nepali, &nextNepali)
	nextRomanian := *view.MustTSConfiguration(romanian)
	nextRomanian.Mappings = nil
	nextRomanian.ObjectRevision++
	state.SetDescriptor(romanian, &nextRomanian)
	nextSpanish := *view.MustTSConfiguration(spanish)
	nextSpanish.Mappings = nil
	nextSpanish.ObjectRevision++
	state.SetDescriptor(spanish, &nextSpanish)
	nextSwedish := *view.MustTSConfiguration(swedish)
	nextSwedish.Mappings = nil
	nextSwedish.ObjectRevision++
	state.SetDescriptor(swedish, &nextSwedish)
	nextTamil := *view.MustTSConfiguration(tamil)
	nextTamil.Mappings = nil
	nextTamil.ObjectRevision++
	state.SetDescriptor(tamil, &nextTamil)
	nextTurkish := *view.MustTSConfiguration(turkish)
	nextTurkish.Mappings = nil
	nextTurkish.ObjectRevision = nextTurkish.Revision() + 1
	state.SetDescriptor(turkish, &nextTurkish)
	nextSerbian := *view.MustTSConfiguration(serbian)
	nextSerbian.Mappings = nil
	nextSerbian.ObjectRevision++
	state.SetDescriptor(serbian, &nextSerbian)
	nextFinnish := *view.MustTSConfiguration(finnish)
	nextFinnish.Mappings = nil
	nextFinnish.ObjectRevision++
	state.SetDescriptor(finnish, &nextFinnish)
	nextCatalan := *view.MustTSConfiguration(catalan)
	nextCatalan.Mappings = nil
	nextCatalan.ObjectRevision++
	state.SetDescriptor(catalan, &nextCatalan)
	nextFrench := *view.MustTSConfiguration(french)
	nextFrench.Mappings = nil
	nextFrench.ObjectRevision++
	state.SetDescriptor(french, &nextFrench)
	nextRussian := *view.MustTSConfiguration(russian)
	nextRussian.Mappings = nil
	nextRussian.ObjectRevision++
	state.SetDescriptor(russian, &nextRussian)
	input.Catalog = view.WithState(state)
	if fresh, err := produce(input); err != nil || fresh == nil || len(fresh) != 0 || !reflect.DeepEqual(rows, retained) {
		t.Fatal("capture retained exact mapping rows", fresh, err)
	}
	empty, err := catalogrt.CaptureRows(input, produce)
	if err != nil || empty == nil || empty.Ref != input.Ref || empty.Anonymous == nil || len(empty.Anonymous) != 0 {
		t.Fatal("empty capture lost anonymous source identity", empty, err)
	}
	reject := func(label string) {
		t.Helper()
		if rows, err := produce(input); rows != nil || err == nil {
			t.Fatal(label, rows, err)
		}
		if got, err := catalogrt.CaptureRows(input, produce); got != nil || err == nil {
			t.Fatal("wrapper published invalid "+label, got, err)
		}
	}
	for _, width := range []int{3, 5} {
		invalid := *source
		invalid.Columns = make([]catalog.Column, width)
		copy(invalid.Columns, source.Columns)
		input.Source = &invalid
		reject("invalid mapping width")
	}
	foreign := engine.New().CatalogRead()
	for i, column := range source.Columns {
		invalid := *source
		invalid.Columns = append([]catalog.Column(nil), source.Columns...)
		invalid.Columns[i].Usage.Type, _ = foreign.LookupType(column.Usage.Type.ID())
		input.Source = &invalid
		reject("foreign mapping column type")
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	input.Context = canceled
	invalid := *source
	invalid.Columns = nil
	input.Source = &invalid
	if rows, err := produce(input); rows != nil || !errors.Is(err, context.Canceled) {
		t.Fatal("mapping capture cancellation", rows, err)
	}
	if got, err := catalogrt.CaptureRows(input, produce); got != nil || !errors.Is(err, context.Canceled) {
		t.Fatal("canceled mapping wrapper published source", got, err)
	}
}

func TestPGTSConfigSeedDependencies(t *testing.T) {
	t.Run("yiddish-frontier", yiddishSeedDependencies)
	e := engine.New()
	original := e.CatalogRead()
	address := ids.ObjectAddress{ClassID: ids.TSConfigurationClassID, ObjectID: 3748}
	seed := original.MustTSConfiguration(address)
	state := catalog.CloneState(original.State())
	dictionary := *original.MustTSDictionary(ids.ObjectAddress{ClassID: ids.TSDictionaryClassID, ObjectID: 3765})
	dictionary.ObjectAddress.ObjectID = 48001
	dictionary.ObjectNamespace = ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: ids.PublicNamespaceOID}
	dictionary.ObjectName = "config_seed_dict"
	state.SetDescriptor(dictionary.Address(), &dictionary)
	state.BindName(catalog.DescriptorNameKey(&dictionary), dictionary.Address())
	view := original.WithState(state)
	if err := view.CatalogOwner().Providers[ids.TSDictionaryClassID].Validate(view, &dictionary); err != nil {
		t.Fatal("custom dictionary authority", err)
	}
	check := func(want []pgcatalog.DependEdge) {
		t.Helper()
		current := view.MustTSConfiguration(address)
		if err := (catalog.TSConfigurationProvider{}).Validate(view, current); err != nil {
			t.Fatal("configuration authority", err)
		}
		edges, err := pgcatalog.CollectDepend(context.Background(), view, core.NewCatalogRuntime(core.CatalogRuntimeFields{}))
		if err != nil {
			t.Fatal(err)
		}
		var actual []pgcatalog.DependEdge
		for _, edge := range edges {
			if edge.Dependent == address {
				actual = append(actual, edge)
			}
		}
		if !reflect.DeepEqual(actual, want) {
			t.Fatalf("seed dependencies got %#v, want %#v", actual, want)
		}
	}
	check(nil)
	next := *seed
	next.Mappings = catalog.CloneTSMappings(seed.Mappings)
	next.ObjectRevision++
	for i := range next.Mappings {
		if next.Mappings[i].TokenID == 1 || next.Mappings[i].TokenID == 3 {
			next.Mappings[i].Dictionaries = []ids.ObjectAddress{dictionary.Address(), dictionary.Address()}
		}
	}
	state.SetDescriptor(address, &next)
	one := []pgcatalog.DependEdge{{Dependent: address, Referenced: dictionary.Address(), DepType: 'n'}}
	check(one)
	for _, token := range []int32{1, 3} {
		for i := range next.Mappings {
			if next.Mappings[i].TokenID == token {
				next.Mappings[i].Dictionaries = seed.Mapping(token)
			}
		}
		if token == 1 {
			check(one)
		} else {
			check(nil)
		}
	}
}
