package control

import (
	"slices"
	"strings"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/tsdict"

	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
	"testing"
)

func snowballUnitSource(t *testing.T) Source {
	t.Helper()
	source, _, _, _ := fdwUnitSource()
	store := catalog.NewStore(*source.Catalog.CatalogOwner(), 30000, 1)
	store.State = source.State
	share := new(catalog.SeedShare)
	store.BeginSeedLocked(share, 256)
	database := &catalog.Database{ObjectAddress: store.DatabaseAddress(), ObjectRevision: 1, ObjectName: "snowball_unit", Owner: source.Bootstrap, AllowConnections: true, ConnectionLimit: -1, DefaultTablespace: catalog.DefaultTablespaceOID}
	source.State.SetDescriptor(database.Address(), database)
	source.State.BindName(catalog.DescriptorNameKey(database), database.Address())
	runtime, err := tsdict.DefaultSnowballDictionary()
	if err != nil {
		t.Fatal(err)
	}
	arabicRuntime, err := tsdict.DefaultArabicSnowballDictionary()
	if err != nil {
		t.Fatal(err)
	}
	armenianRuntime, err := tsdict.DefaultArmenianSnowballDictionary()
	if err != nil {
		t.Fatal(err)
	}
	basqueRuntime, err := tsdict.DefaultBasqueSnowballDictionary()
	if err != nil {
		t.Fatal(err)
	}
	catalanRuntime, err := tsdict.DefaultCatalanSnowballDictionary()
	if err != nil {
		t.Fatal(err)
	}
	danishRuntime, err := tsdict.DefaultDanishSnowballDictionary()
	if err != nil {
		t.Fatal(err)
	}
	dutchRuntime, err := tsdict.DefaultDutchSnowballDictionary()
	if err != nil {
		t.Fatal(err)
	}
	estonianRuntime, err := tsdict.DefaultEstonianSnowballDictionary()
	if err != nil {
		t.Fatal(err)
	}
	frenchRuntime, err := tsdict.DefaultFrenchSnowballDictionary()
	if err != nil {
		t.Fatal(err)
	}
	finnishRuntime, err := tsdict.DefaultFinnishSnowballDictionary()
	if err != nil {
		t.Fatal(err)
	}
	germanRuntime, err := tsdict.DefaultGermanSnowballDictionary()
	if err != nil {
		t.Fatal(err)
	}
	greekRuntime, err := tsdict.DefaultGreekSnowballDictionary()
	if err != nil {
		t.Fatal(err)
	}
	hindiRuntime, err := tsdict.DefaultHindiSnowballDictionary()
	if err != nil {
		t.Fatal(err)
	}
	hungarianRuntime, err := tsdict.DefaultHungarianSnowballDictionary()
	if err != nil {
		t.Fatal(err)
	}
	irishRuntime, err := tsdict.DefaultIrishSnowballDictionary()
	if err != nil {
		t.Fatal(err)
	}
	italianRuntime, err := tsdict.DefaultItalianSnowballDictionary()
	if err != nil {
		t.Fatal(err)
	}
	lithuanianRuntime, err := tsdict.DefaultLithuanianSnowballDictionary()
	if err != nil {
		t.Fatal(err)
	}
	norwegianRuntime, err := tsdict.DefaultNorwegianSnowballDictionary()
	if err != nil {
		t.Fatal(err)
	}
	portugueseRuntime, err := tsdict.DefaultPortugueseSnowballDictionary()
	if err != nil {
		t.Fatal(err)
	}
	russianRuntime, err := tsdict.DefaultRussianSnowballDictionary()
	if err != nil {
		t.Fatal(err)
	}
	serbianRuntime, err := tsdict.DefaultSerbianSnowballDictionary()
	if err != nil {
		t.Fatal(err)
	}
	turkishRuntime, err := tsdict.DefaultTurkishSnowballDictionary()
	if err != nil {
		t.Fatal(err)
	}
	tamilRuntime, err := tsdict.DefaultTamilSnowballDictionary()
	if err != nil {
		t.Fatal(err)
	}
	swedishRuntime, err := tsdict.DefaultSwedishSnowballDictionary()
	if err != nil {
		t.Fatal(err)
	}
	yiddishRuntime, err := tsdict.DefaultYiddishSnowballDictionary()
	if err != nil {
		t.Fatal(err)
	}
	indonesianRuntime, err := tsdict.DefaultIndonesianSnowballDictionary()
	if err != nil {
		t.Fatal(err)
	}
	nepaliRuntime, err := tsdict.DefaultNepaliSnowballDictionary()
	if err != nil {
		t.Fatal(err)
	}
	romanianRuntime, err := tsdict.DefaultRomanianSnowballDictionary()
	if err != nil {
		t.Fatal(err)
	}
	spanishRuntime, err := tsdict.DefaultSpanishSnowballDictionary()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.InstallSnowballLocked(catalog.InstallSnowballLockedInput{
		Owner:             source.Bootstrap,
		EnglishRuntime:    runtime,
		ArabicRuntime:     arabicRuntime,
		ArmenianRuntime:   armenianRuntime,
		BasqueRuntime:     basqueRuntime,
		DanishRuntime:     danishRuntime,
		DutchRuntime:      dutchRuntime,
		EstonianRuntime:   estonianRuntime,
		GermanRuntime:     germanRuntime,
		GreekRuntime:      greekRuntime,
		HindiRuntime:      hindiRuntime,
		HungarianRuntime:  hungarianRuntime,
		IrishRuntime:      irishRuntime,
		ItalianRuntime:    italianRuntime,
		LithuanianRuntime: lithuanianRuntime,
		NorwegianRuntime:  norwegianRuntime,
		PortugueseRuntime: portugueseRuntime,
		YiddishRuntime:    yiddishRuntime,
		IndonesianRuntime: indonesianRuntime,
		NepaliRuntime:     nepaliRuntime,
		RomanianRuntime:   romanianRuntime,
		SpanishRuntime:    spanishRuntime,
		SwedishRuntime:    swedishRuntime,
		TamilRuntime:      tamilRuntime,
		TurkishRuntime:    turkishRuntime,
		SerbianRuntime:    serbianRuntime,
		FinnishRuntime:    finnishRuntime,
		CatalanRuntime:    catalanRuntime,
		FrenchRuntime:     frenchRuntime,
		RussianRuntime:    russianRuntime,
	}); err != nil {
		t.Fatal(err)
	}
	// The FDW fixture already owns ACL and integer types, including their arrays.
	// Preserve those descriptors and install each remaining builtin only once.
	var missingTypes []*sqltype.Descriptor
	for _, typ := range sqltype.Builtins() {
		address := ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(typ.ID())}
		if source.State.Get(address) == nil {
			missingTypes = append(missingTypes, typ)
		}
	}
	catalog.InstallBuiltinTypes(source.State, missingTypes, source.Bootstrap)
	catalog.InstallBuiltinTSParsers(source.State)
	catalog.InstallBuiltinTSConfigurations(source.State, source.Bootstrap)
	// Finalize the genuine immutable defaults on the same owner used by replay.
	store.FinishSeedLocked(share)
	source.Catalog = store.Read(source.State)
	source.OriginalCatalog = source.Catalog
	source.Catalog.CatalogOwner().Providers[ids.TSDictionaryClassID] = extension.CatalogProvider{Class: ids.TSDictionaryClassID}
	return source
}

func TestSnowballSeedReplay(t *testing.T) {
	t.Run("hindi", hindiSeedReplay)
	source := snowballUnitSource(t)
	var seed *catalog.TSDictionary
	for _, descriptor := range source.State.Descriptors() {
		if d, ok := descriptor.(*catalog.TSDictionary); ok && d.SeedName() == "english_stem" {
			seed = d
		}
	}
	if seed == nil {
		t.Fatal("missing English seed")
	}
	for _, tc := range []struct {
		name    string
		options []catalog.DictionaryOption
		want    string
	}{
		{"stock", seed.SeedOptions(), ""},
		{"removed", []catalog.DictionaryOption{{Name: "language", Value: "english", Supplied: true}}, " (language, stopwords, language = 'english')"},
		{"explicit_empty", []catalog.DictionaryOption{{Name: "language", Value: "english", Supplied: true}, {Name: "stopwords", Supplied: true}}, " (language, stopwords, language = 'english', stopwords = '')"},
		{"spelling_order", []catalog.DictionaryOption{{Name: "stopwords", Value: "english", Supplied: true}, {Name: "language", Value: "EnGlIsH", Supplied: true}}, " (language, stopwords, stopwords = 'english', language = 'EnGlIsH')"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := *seed
			d.Options = tc.options
			if got := seedDictionaryOptionDelta(&d); got != tc.want {
				t.Fatal(got, tc.want)
			}
			if tc.want != "" {
				changes := []catalog.DictionaryOption{{Name: "language"}, {Name: "stopwords"}}
				changes = append(changes, tc.options...)
				if got := extension.MergeDictionaryOptions(d.SeedOptions(), changes); !slices.Equal(got, tc.options) {
					t.Fatal("ordered default delta", got, tc.options)
				}
			}
		})
	}
	var arabic *catalog.TSDictionary
	for _, descriptor := range source.State.Descriptors() {
		if d, ok := descriptor.(*catalog.TSDictionary); ok && d.SeedName() == "arabic_stem" {
			arabic = d
		}
	}
	if arabic == nil {
		t.Fatal("missing Arabic seed")
	}
	for _, tc := range []struct {
		name    string
		options []catalog.DictionaryOption
		want    string
	}{
		{"stock", []catalog.DictionaryOption{{Name: "language", Value: "arabic", Supplied: true}}, ""},
		{"added_list", []catalog.DictionaryOption{{Name: "language", Value: "arabic", Supplied: true}, {Name: "stopwords", Value: "english", Supplied: true}}, " (language, language = 'arabic', stopwords = 'english')"},
		{"explicit_empty", []catalog.DictionaryOption{{Name: "language", Value: "arabic", Supplied: true}, {Name: "stopwords", Supplied: true}}, " (language, language = 'arabic', stopwords = '')"},
		{"spelling_order", []catalog.DictionaryOption{{Name: "stopwords", Value: "english", Supplied: true}, {Name: "language", Value: "ArAbIc", Supplied: true}}, " (language, stopwords = 'english', language = 'ArAbIc')"},
	} {
		t.Run("arabic/"+tc.name, func(t *testing.T) {
			d := *arabic
			d.Options = tc.options
			if got := seedDictionaryOptionDelta(&d); got != tc.want {
				t.Fatal(got, tc.want)
			}
			changes := append([]catalog.DictionaryOption{{Name: "language"}}, tc.options...)
			if got := extension.MergeDictionaryOptions(arabic.SeedOptions(), changes); !slices.Equal(got, tc.options) {
				t.Fatal("Arabic ordered language-only delta", got, tc.options)
			}
		})
	}
	var armenian *catalog.TSDictionary
	for _, descriptor := range source.State.Descriptors() {
		if d, ok := descriptor.(*catalog.TSDictionary); ok && d.SeedName() == "armenian_stem" {
			armenian = d
		}
	}
	if armenian == nil {
		t.Fatal("missing Armenian seed")
	}
	for _, tc := range []struct {
		name    string
		options []catalog.DictionaryOption
		want    string
	}{
		{"stock", []catalog.DictionaryOption{{Name: "language", Value: "armenian", Supplied: true}}, ""},
		{"removed_list", []catalog.DictionaryOption{{Name: "language", Value: "armenian", Supplied: true}}, ""},
		{"added_list", []catalog.DictionaryOption{{Name: "language", Value: "armenian", Supplied: true}, {Name: "stopwords", Value: "english", Supplied: true}}, " (language, language = 'armenian', stopwords = 'english')"},
		{"explicit_empty", []catalog.DictionaryOption{{Name: "language", Value: "armenian", Supplied: true}, {Name: "stopwords", Supplied: true}}, " (language, language = 'armenian', stopwords = '')"},
		{"spelling_order", []catalog.DictionaryOption{{Name: "stopwords", Value: "english", Supplied: true}, {Name: "language", Value: "ArMeNiAn", Supplied: true}}, " (language, stopwords = 'english', language = 'ArMeNiAn')"},
	} {
		t.Run("armenian/"+tc.name, func(t *testing.T) {
			d := *armenian
			d.Options = tc.options
			if got := seedDictionaryOptionDelta(&d); got != tc.want {
				t.Fatal(got, tc.want)
			}
			// Apply the actual emitted remove/append contract after stock
			// initialization, not after the source's edited options.
			changes := append([]catalog.DictionaryOption{{Name: "language"}}, tc.options...)
			if got := extension.MergeDictionaryOptions(armenian.SeedOptions(), changes); !slices.Equal(got, tc.options) {
				t.Fatal("Armenian ordered language-only delta", got, tc.options)
			}
			withList := append(armenian.SeedOptions(), catalog.DictionaryOption{Name: "stopwords", Value: "english", Supplied: true})
			if tc.name == "removed_list" {
				removed := extension.MergeDictionaryOptions(withList, []catalog.DictionaryOption{{Name: "stopwords"}})
				if !slices.Equal(removed, tc.options) {
					t.Fatal("Armenian explicit list removal", removed, tc.options)
				}
			}
		})
	}
	var basque *catalog.TSDictionary
	for _, descriptor := range source.State.Descriptors() {
		if d, ok := descriptor.(*catalog.TSDictionary); ok && d.SeedName() == "basque_stem" {
			basque = d
		}
	}
	if basque == nil {
		t.Fatal("missing Basque seed")
	}
	for _, tc := range []struct {
		name    string
		options []catalog.DictionaryOption
		want    string
	}{
		{"stock", []catalog.DictionaryOption{{Name: "language", Value: "basque", Supplied: true}}, ""},
		{"removed_list", []catalog.DictionaryOption{{Name: "language", Value: "basque", Supplied: true}}, ""},
		{"added_list", []catalog.DictionaryOption{{Name: "language", Value: "basque", Supplied: true}, {Name: "stopwords", Value: "english", Supplied: true}}, " (language, language = 'basque', stopwords = 'english')"},
		{"explicit_empty", []catalog.DictionaryOption{{Name: "language", Value: "basque", Supplied: true}, {Name: "stopwords", Supplied: true}}, " (language, language = 'basque', stopwords = '')"},
		{"spelling_order", []catalog.DictionaryOption{{Name: "stopwords", Value: "english", Supplied: true}, {Name: "language", Value: "BaSqUe", Supplied: true}}, " (language, stopwords = 'english', language = 'BaSqUe')"},
	} {
		t.Run("basque/"+tc.name, func(t *testing.T) {
			d := *basque
			d.Options = tc.options
			if got := seedDictionaryOptionDelta(&d); got != tc.want {
				t.Fatal(got, tc.want)
			}
			// Apply the actual emitted remove/append contract after stock
			// initialization, not after the source's edited options.
			changes := append([]catalog.DictionaryOption{{Name: "language"}}, tc.options...)
			if got := extension.MergeDictionaryOptions(basque.SeedOptions(), changes); !slices.Equal(got, tc.options) {
				t.Fatal("Basque ordered language-only delta", got, tc.options)
			}
			withList := append(basque.SeedOptions(), catalog.DictionaryOption{Name: "stopwords", Value: "english", Supplied: true})
			if tc.name == "removed_list" {
				removed := extension.MergeDictionaryOptions(withList, []catalog.DictionaryOption{{Name: "stopwords"}})
				if !slices.Equal(removed, tc.options) {
					t.Fatal("Basque explicit list removal", removed, tc.options)
				}
			}
		})
	}
	var catalan *catalog.TSDictionary
	for _, descriptor := range source.State.Descriptors() {
		if d, ok := descriptor.(*catalog.TSDictionary); ok && d.SeedName() == "catalan_stem" {
			catalan = d
		}
	}
	if catalan == nil {
		t.Fatal("missing Catalan seed")
	}
	for _, tc := range []struct {
		name    string
		options []catalog.DictionaryOption
		want    string
	}{
		{"stock", []catalog.DictionaryOption{{Name: "language", Value: "catalan", Supplied: true}}, ""},
		{"removed_list", []catalog.DictionaryOption{{Name: "language", Value: "catalan", Supplied: true}}, ""},
		{"added_list", []catalog.DictionaryOption{{Name: "language", Value: "catalan", Supplied: true}, {Name: "stopwords", Value: "english", Supplied: true}}, " (language, language = 'catalan', stopwords = 'english')"},
		{"explicit_empty", []catalog.DictionaryOption{{Name: "language", Value: "catalan", Supplied: true}, {Name: "stopwords", Supplied: true}}, " (language, language = 'catalan', stopwords = '')"},
		{"spelling_order", []catalog.DictionaryOption{{Name: "stopwords", Value: "english", Supplied: true}, {Name: "language", Value: "CaTaLaN", Supplied: true}}, " (language, stopwords = 'english', language = 'CaTaLaN')"},
	} {
		t.Run("catalan/"+tc.name, func(t *testing.T) {
			d := *catalan
			d.Options = tc.options
			if got := seedDictionaryOptionDelta(&d); got != tc.want {
				t.Fatal(got, tc.want)
			}
			changes := append([]catalog.DictionaryOption{{Name: "language"}}, tc.options...)
			if got := extension.MergeDictionaryOptions(catalan.SeedOptions(), changes); !slices.Equal(got, tc.options) {
				t.Fatal("Catalan ordered language-only delta", got, tc.options)
			}
			if tc.name == "removed_list" {
				withList := append(catalan.SeedOptions(), catalog.DictionaryOption{Name: "stopwords", Value: "english", Supplied: true})
				if got := extension.MergeDictionaryOptions(withList, []catalog.DictionaryOption{{Name: "stopwords"}}); !slices.Equal(got, tc.options) {
					t.Fatal("Catalan explicit list removal", got, tc.options)
				}
			}
		})
	}
	var danish *catalog.TSDictionary
	for _, descriptor := range source.State.Descriptors() {
		if d, ok := descriptor.(*catalog.TSDictionary); ok && d.SeedName() == "danish_stem" {
			danish = d
		}
	}
	if danish == nil {
		t.Fatal("missing Danish seed")
	}
	for _, tc := range []struct {
		name    string
		options []catalog.DictionaryOption
		want    string
	}{
		{"stock", danish.SeedOptions(), ""},
		{"removed", []catalog.DictionaryOption{{Name: "language", Value: "danish", Supplied: true}}, " (language, stopwords, language = 'danish')"},
		{"explicit_empty", []catalog.DictionaryOption{{Name: "language", Value: "danish", Supplied: true}, {Name: "stopwords", Supplied: true}}, " (language, stopwords, language = 'danish', stopwords = '')"},
		{"spelling_order", []catalog.DictionaryOption{{Name: "stopwords", Value: "danish", Supplied: true}, {Name: "language", Value: "DaNiSh", Supplied: true}}, " (language, stopwords, stopwords = 'danish', language = 'DaNiSh')"},
	} {
		t.Run("danish/"+tc.name, func(t *testing.T) {
			d := *danish
			d.Options = tc.options
			if got := seedDictionaryOptionDelta(&d); got != tc.want {
				t.Fatal(got, tc.want)
			}
			if tc.want != "" {
				changes := append([]catalog.DictionaryOption{{Name: "language"}, {Name: "stopwords"}}, tc.options...)
				if got := extension.MergeDictionaryOptions(d.SeedOptions(), changes); !slices.Equal(got, tc.options) {
					t.Fatal("Danish ordered canonical default delta", got, tc.options)
				}
			}
		})
	}
	var dutch *catalog.TSDictionary
	for _, descriptor := range source.State.Descriptors() {
		if d, ok := descriptor.(*catalog.TSDictionary); ok && d.SeedName() == "dutch_stem" {
			dutch = d
		}
	}
	if dutch == nil {
		t.Fatal("missing Dutch seed")
	}
	for _, tc := range []struct {
		name    string
		options []catalog.DictionaryOption
		want    string
	}{
		{"stock", dutch.SeedOptions(), ""},
		{"removed", []catalog.DictionaryOption{{Name: "language", Value: "dutch", Supplied: true}}, " (language, stopwords, language = 'dutch')"},
		{"explicit_empty", []catalog.DictionaryOption{{Name: "language", Value: "dutch", Supplied: true}, {Name: "stopwords", Supplied: true}}, " (language, stopwords, language = 'dutch', stopwords = '')"},
		{"spelling_order", []catalog.DictionaryOption{{Name: "stopwords", Value: "dutch", Supplied: true}, {Name: "language", Value: "DuTcH", Supplied: true}}, " (language, stopwords, stopwords = 'dutch', language = 'DuTcH')"},
	} {
		t.Run("dutch/"+tc.name, func(t *testing.T) {
			d := *dutch
			d.Options = tc.options
			if got := seedDictionaryOptionDelta(&d); got != tc.want {
				t.Fatal(got, tc.want)
			}
			if tc.want != "" {
				changes := append([]catalog.DictionaryOption{{Name: "language"}, {Name: "stopwords"}}, tc.options...)
				if got := extension.MergeDictionaryOptions(d.SeedOptions(), changes); !slices.Equal(got, tc.options) {
					t.Fatal("Dutch ordered canonical default delta", got, tc.options)
				}
			}
		})
	}
	var estonian *catalog.TSDictionary
	for _, descriptor := range source.State.Descriptors() {
		if d, ok := descriptor.(*catalog.TSDictionary); ok && d.SeedName() == "estonian_stem" {
			estonian = d
		}
	}
	if estonian == nil {
		t.Fatal("missing Estonian seed")
	}
	for _, tc := range []struct {
		name    string
		options []catalog.DictionaryOption
		want    string
	}{
		{"stock", []catalog.DictionaryOption{{Name: "language", Value: "estonian", Supplied: true}}, ""},
		{"removed_list", []catalog.DictionaryOption{{Name: "language", Value: "estonian", Supplied: true}}, ""},
		{"added_list", []catalog.DictionaryOption{{Name: "language", Value: "estonian", Supplied: true}, {Name: "stopwords", Value: "english", Supplied: true}}, " (language, language = 'estonian', stopwords = 'english')"},
		{"explicit_empty", []catalog.DictionaryOption{{Name: "language", Value: "estonian", Supplied: true}, {Name: "stopwords", Supplied: true}}, " (language, language = 'estonian', stopwords = '')"},
		{"spelling_order", []catalog.DictionaryOption{{Name: "stopwords", Value: "english", Supplied: true}, {Name: "language", Value: "EsToNiAn", Supplied: true}}, " (language, stopwords = 'english', language = 'EsToNiAn')"},
	} {
		t.Run("estonian/"+tc.name, func(t *testing.T) {
			d := *estonian
			d.Options = tc.options
			if got := seedDictionaryOptionDelta(&d); got != tc.want {
				t.Fatal(got, tc.want)
			}
			// Apply the actual emitted remove/append contract after stock
			// initialization, not after the source's edited options.
			changes := append([]catalog.DictionaryOption{{Name: "language"}}, tc.options...)
			if got := extension.MergeDictionaryOptions(estonian.SeedOptions(), changes); !slices.Equal(got, tc.options) {
				t.Fatal("Estonian ordered language-only delta", got, tc.options)
			}
			withList := append(estonian.SeedOptions(), catalog.DictionaryOption{Name: "stopwords", Value: "english", Supplied: true})
			if tc.name == "removed_list" {
				removed := extension.MergeDictionaryOptions(withList, []catalog.DictionaryOption{{Name: "stopwords"}})
				if !slices.Equal(removed, tc.options) {
					t.Fatal("Estonian explicit list removal", removed, tc.options)
				}
			}
		})
	}
	var french *catalog.TSDictionary
	for _, descriptor := range source.State.Descriptors() {
		if d, ok := descriptor.(*catalog.TSDictionary); ok && d.SeedName() == "french_stem" {
			french = d
		}
	}
	if french == nil {
		t.Fatal("missing French seed")
	}
	for _, tc := range []struct {
		name    string
		options []catalog.DictionaryOption
		want    string
	}{
		{"stock", french.SeedOptions(), ""},
		{"removed", []catalog.DictionaryOption{{Name: "language", Value: "french", Supplied: true}}, " (language, stopwords, language = 'french')"},
		{"explicit_empty", []catalog.DictionaryOption{{Name: "language", Value: "french", Supplied: true}, {Name: "stopwords", Supplied: true}}, " (language, stopwords, language = 'french', stopwords = '')"},
		{"spelling_order", []catalog.DictionaryOption{{Name: "stopwords", Value: "french", Supplied: true}, {Name: "language", Value: "FrEnCh", Supplied: true}}, " (language, stopwords, stopwords = 'french', language = 'FrEnCh')"},
	} {
		t.Run("french/"+tc.name, func(t *testing.T) {
			d := *french
			d.Options = tc.options
			if got := seedDictionaryOptionDelta(&d); got != tc.want {
				t.Fatal(got, tc.want)
			}
			if tc.want != "" {
				changes := append([]catalog.DictionaryOption{{Name: "language"}, {Name: "stopwords"}}, tc.options...)
				if got := extension.MergeDictionaryOptions(french.SeedOptions(), changes); !slices.Equal(got, tc.options) {
					t.Fatal("French complete ordered default delta", got, tc.options)
				}
			}
		})
	}
	var german *catalog.TSDictionary
	for _, descriptor := range source.State.Descriptors() {
		if d, ok := descriptor.(*catalog.TSDictionary); ok && d.SeedName() == "german_stem" {
			german = d
		}
	}
	if german == nil {
		t.Fatal("missing German seed")
	}
	for _, tc := range []struct {
		name    string
		options []catalog.DictionaryOption
		want    string
	}{
		{"stock", german.SeedOptions(), ""},
		{"removed", []catalog.DictionaryOption{{Name: "language", Value: "german", Supplied: true}}, " (language, stopwords, language = 'german')"},
		{"explicit_empty", []catalog.DictionaryOption{{Name: "language", Value: "german", Supplied: true}, {Name: "stopwords", Supplied: true}}, " (language, stopwords, language = 'german', stopwords = '')"},
		{"spelling_order", []catalog.DictionaryOption{{Name: "stopwords", Value: "german", Supplied: true}, {Name: "language", Value: "GeRmAn", Supplied: true}}, " (language, stopwords, stopwords = 'german', language = 'GeRmAn')"},
	} {
		t.Run("german/"+tc.name, func(t *testing.T) {
			d := *german
			d.Options = tc.options
			if got := seedDictionaryOptionDelta(&d); got != tc.want {
				t.Fatal(got, tc.want)
			}
			if tc.want != "" {
				changes := append([]catalog.DictionaryOption{{Name: "language"}, {Name: "stopwords"}}, tc.options...)
				if got := extension.MergeDictionaryOptions(d.SeedOptions(), changes); !slices.Equal(got, tc.options) {
					t.Fatal("German ordered canonical default delta", got, tc.options)
				}
			}
		})
	}
	var finnish *catalog.TSDictionary
	for _, descriptor := range source.State.Descriptors() {
		if d, ok := descriptor.(*catalog.TSDictionary); ok && d.SeedName() == "finnish_stem" {
			finnish = d
		}
	}
	if finnish == nil {
		t.Fatal("missing Finnish seed")
	}
	for _, tc := range []struct {
		name    string
		options []catalog.DictionaryOption
		want    string
	}{
		{"stock", []catalog.DictionaryOption{{Name: "language", Value: "finnish", Supplied: true}, {Name: "stopwords", Value: "finnish", Supplied: true}}, ""},
		{"removed", []catalog.DictionaryOption{{Name: "language", Value: "finnish", Supplied: true}}, " (language, stopwords, language = 'finnish')"},
		{"empty", []catalog.DictionaryOption{{Name: "language", Value: "finnish", Supplied: true}, {Name: "stopwords", Supplied: true}}, " (language, stopwords, language = 'finnish', stopwords = '')"},
		{"ordered", []catalog.DictionaryOption{{Name: "stopwords", Value: "finnish", Supplied: true}, {Name: "language", Value: "FiNnIsH", Supplied: true}}, " (language, stopwords, stopwords = 'finnish', language = 'FiNnIsH')"},
	} {
		t.Run("finnish/"+tc.name, func(t *testing.T) {
			d := *finnish
			d.Options = tc.options
			if got := seedDictionaryOptionDelta(&d); got != tc.want {
				t.Fatal(got, tc.want)
			}
			changes := append([]catalog.DictionaryOption{{Name: "language"}, {Name: "stopwords"}}, tc.options...)
			if got := extension.MergeDictionaryOptions(d.SeedOptions(), changes); !slices.Equal(got, tc.options) {
				t.Fatal("Finnish ordered defaults", got, tc.options)
			}
		})
	}
	// All bootstrap dictionaries participate in the same collision graph, including
	// all twenty-nine allocated Snowball languages and fixed simple, independent of descriptor iteration.
	changed := *seed
	changed.ObjectName = "simple"
	changed.Options = []catalog.DictionaryOption{{Name: "language", Value: "english", Supplied: true}}
	r, err := tsdict.CompileSnowballDictionary(t.Context(), "english", "")
	if err != nil {
		t.Fatal(err)
	}
	changed.Runtime = r
	simple := source.State.MustTSDictionary(ids.ObjectAddress{ClassID: ids.TSDictionaryClassID, ObjectID: 3765})
	moved := *simple
	moved.ObjectName = "english_stem"
	source.State.UnbindName(catalog.DescriptorNameKey(simple))
	source.State.UnbindName(catalog.DescriptorNameKey(seed))
	source.State.SetDescriptor(changed.Address(), &changed)
	source.State.BindName(catalog.DescriptorNameKey(&changed), changed.Address())
	source.State.SetDescriptor(moved.Address(), &moved)
	source.State.BindName(catalog.DescriptorNameKey(&moved), moved.Address())
	script := &dumpScript{Capture: &Capture{Catalog: source.Catalog, DomainRoles: source.DomainRoles}}
	providers, err := script.dictionaryProviderReplays()
	if err != nil {
		t.Fatal(err)
	}
	if len(providers) != 30 {
		t.Fatal("actual initialized dictionary inventory", providers)
	}
	lines, err := planProviderReplay(providers)
	if err != nil {
		t.Fatal(err)
	}
	// Three collision moves and one explicit removal/options refresh; no CREATE.
	if len(lines) != 4 {
		t.Fatal(lines)
	}
	want := "ALTER TEXT SEARCH DICTIONARY \"pg_catalog\".\"simple\" (language, stopwords, language = 'english');\n"
	if lines[3] != want {
		t.Fatal(lines, want)
	}
	// Intrinsic helpers and the private-marker template replay their actual
	// bootstrap identities, never ordinary CREATE declarations or release slots.
	template, ok := source.Catalog.TSTemplate(seed.Template)
	if !ok {
		t.Fatal("missing genuine Snowball template")
	}
	init := source.Catalog.MustProcedure(template.Init)
	renamedInit := *init
	renamedInit.ObjectName = "saved_snowball_init"
	source.State.UnbindName(catalog.DescriptorNameKey(init))
	source.State.SetDescriptor(init.Address(), &renamedInit)
	source.State.BindName(catalog.DescriptorNameKey(&renamedInit), init.Address())
	renamedTemplate := *template
	renamedTemplate.ObjectName = "saved_snowball_template"
	source.State.UnbindName(catalog.DescriptorNameKey(template))
	source.State.SetDescriptor(template.Address(), &renamedTemplate)
	source.State.BindName(catalog.DescriptorNameKey(&renamedTemplate), template.Address())
	templates, err := script.templateProviderReplays()
	if err != nil {
		t.Fatal(err)
	}
	templateLines, err := planProviderReplay(templates)
	if err != nil || len(templateLines) != 1 || templateLines[0] != "ALTER TEXT SEARCH TEMPLATE \"pg_catalog\".\"snowball\" RENAME TO \"saved_snowball_template\";\n" {
		t.Fatal("canonical intrinsic template replay", templateLines, err)
	}
	collection := &dumpCollection{Capture: script.Capture, source: source}
	if err := collection.collectProvider(&renamedInit); err != nil {
		t.Fatal(err)
	}
	helperLines, err := planProviderReplay(collection.Providers)
	if err != nil || len(helperLines) != 1 || helperLines[0] != "ALTER FUNCTION \"pg_catalog\".\"dsnowball_init\"(pg_catalog.internal) RENAME TO \"saved_snowball_init\";\n" {
		t.Fatal("canonical allocated helper replay", helperLines, err)
	}
	if strings.Contains(strings.Join(append(templateLines, helperLines...), ""), "CREATE") {
		t.Fatal("intrinsic replay duplicated bootstrap identities")
	}
}

func TestSnowballGreekSeedReplay(t *testing.T) {
	source := snowballUnitSource(t)
	var seed *catalog.TSDictionary
	for _, descriptor := range source.State.Descriptors() {
		if d, ok := descriptor.(*catalog.TSDictionary); ok && d.SeedName() == "greek_stem" {
			seed = d
		}
	}
	if seed == nil {
		t.Fatal("missing genuine Greek seed")
	}
	for _, tc := range []struct {
		name    string
		options []catalog.DictionaryOption
		want    string
	}{
		{"stock", []catalog.DictionaryOption{{Name: "language", Value: "greek", Supplied: true}}, ""},
		{"removed_list", []catalog.DictionaryOption{{Name: "language", Value: "greek", Supplied: true}}, ""},
		{"added_list", []catalog.DictionaryOption{{Name: "language", Value: "greek", Supplied: true}, {Name: "stopwords", Value: "english", Supplied: true}}, " (language, language = 'greek', stopwords = 'english')"},
		{"explicit_empty", []catalog.DictionaryOption{{Name: "language", Value: "greek", Supplied: true}, {Name: "stopwords", Supplied: true}}, " (language, language = 'greek', stopwords = '')"},
		{"spelling_order", []catalog.DictionaryOption{{Name: "stopwords", Value: "english", Supplied: true}, {Name: "language", Value: "GrEeK", Supplied: true}}, " (language, stopwords = 'english', language = 'GrEeK')"},
		{"provider", []catalog.DictionaryOption{{Name: "language", Value: "english", Supplied: true}}, " (language, language = 'english')"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := *seed
			d.Options = tc.options
			if got := seedDictionaryOptionDelta(&d); got != tc.want {
				t.Fatal("exact ordered language-only delta", got, tc.want)
			}
			if tc.want != "" {
				changes := append([]catalog.DictionaryOption{{Name: "language"}}, tc.options...)
				if got := extension.MergeDictionaryOptions(seed.SeedOptions(), changes); !slices.Equal(got, tc.options) {
					t.Fatal("Greek ordered canonical replay", got, tc.options)
				}
			}
			if tc.name == "removed_list" {
				withList := append(seed.SeedOptions(), catalog.DictionaryOption{Name: "stopwords", Value: "english", Supplied: true})
				if got := extension.MergeDictionaryOptions(withList, []catalog.DictionaryOption{{Name: "stopwords"}}); !slices.Equal(got, tc.options) {
					t.Fatal("Greek explicit list removal", got, tc.options)
				}
			}
		})
	}
	changed := *seed
	changed.ObjectName = "saved_greek"
	changed.Options = []catalog.DictionaryOption{{Name: "stopwords", Value: "english", Supplied: true}, {Name: "language", Value: "GrEeK", Supplied: true}}
	runtime, err := tsdict.CompileSnowballDictionary(t.Context(), "GrEeK", "english")
	if err != nil {
		t.Fatal(err)
	}
	changed.Runtime = runtime
	source.State.UnbindName(catalog.DescriptorNameKey(seed))
	source.State.SetDescriptor(changed.Address(), &changed)
	source.State.BindName(catalog.DescriptorNameKey(&changed), changed.Address())
	script := &dumpScript{Capture: &Capture{Catalog: source.Catalog, DomainRoles: source.DomainRoles}}
	providers, err := script.dictionaryProviderReplays()
	if err != nil || len(providers) != 30 {
		t.Fatal("actual Greek dictionary replay inventory", providers, err)
	}
	lines, err := planProviderReplay(providers)
	want := "ALTER TEXT SEARCH DICTIONARY \"pg_catalog\".\"greek_stem\" RENAME TO \"saved_greek\";\n" +
		"ALTER TEXT SEARCH DICTIONARY \"pg_catalog\".\"saved_greek\" (language, stopwords = 'english', language = 'GrEeK');\n"
	if err != nil || strings.Join(lines, "") != want {
		t.Fatal("canonical Greek identity and exact options replay", lines, err)
	}
	providers, err = script.configurationProviderReplays()
	if err != nil || len(providers) != 30 {
		t.Fatal("actual Greek configuration replay inventory", providers, err)
	}
	if lines, err := planProviderReplay(providers); err != nil || len(lines) != 0 {
		t.Fatal("unchanged configurations duplicated", lines, err)
	}
	address := source.Catalog.NameAddress(ids.NameKey{ClassID: ids.TSConfigurationClassID, Namespace: seed.Namespace(), Name: "greek"})
	configuration := source.Catalog.MustTSConfiguration(address)
	moved := *configuration
	moved.ObjectName = "saved_greek_config"
	source.State.UnbindName(catalog.DescriptorNameKey(configuration))
	source.State.SetDescriptor(address, &moved)
	source.State.BindName(catalog.DescriptorNameKey(&moved), address)
	providers, err = script.configurationProviderReplays()
	if err != nil {
		t.Fatal(err)
	}
	lines, err = planProviderReplay(providers)
	if err != nil || strings.Join(lines, "") != "ALTER TEXT SEARCH CONFIGURATION \"pg_catalog\".\"greek\" RENAME TO \"saved_greek_config\";\n" {
		t.Fatal("canonical Greek configuration replay", lines, err)
	}
}
