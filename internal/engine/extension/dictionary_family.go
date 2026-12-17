package extension

import (
	"context"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/tsdict"
)

// dictionaryFamily selects only validated intrinsic callbacks or released
// callbacks from one genuine cohort. Current extension membership is unrelated.
// Unavailable means valid metadata whose native callback combination is
// unavailable.
type dictionaryFamily uint8

const (
	dictionaryFamilyUnavailable dictionaryFamily = iota
	dictionaryFamilySimple
	dictionaryFamilyUnaccent
	dictionaryFamilySnowball
	dictionaryFamilySynonym
	dictionaryFamilyThesaurus
	dictionaryFamilyIspell
	dictionaryFamilyInt
	dictionaryFamilyXsyn
)

type dictionaryFamilyHandler struct {
	compile  func(ctx context.Context, view catalog.Read, template *catalog.TSTemplate, options []catalog.DictionaryOption, files *tsdict.DictionaryFiles) (catalog.DictionaryRuntime, error)
	validate func(template *catalog.TSTemplate, d *catalog.TSDictionary) error
}

var dictionaryFamilyHandlers = [...]dictionaryFamilyHandler{
	dictionaryFamilyUnavailable: {compile: compileUnsupportedDictionary, validate: validateUnavailableDictionary},
	dictionaryFamilySimple:      {compile: compileSimpleDictionary, validate: validateSimpleDictionary},
	dictionaryFamilyUnaccent:    {compile: compileUnaccentDictionary, validate: validateUnaccentDictionary},
	dictionaryFamilySnowball:    {compile: compileSnowballDictionary, validate: validateSnowballDictionary},
	dictionaryFamilySynonym:     {compile: compileSynonymDictionary, validate: validateSynonymDictionary},
	dictionaryFamilyThesaurus:   {compile: compileUnsupportedDictionary, validate: validateThesaurusDictionary},
	dictionaryFamilyIspell:      {compile: compileIspellDictionary, validate: validateIspellDictionary},
	dictionaryFamilyInt:         {compile: compileIntDictionary, validate: validateIntDictionary},
	dictionaryFamilyXsyn:        {compile: compileXsynDictionary, validate: validateXsynDictionary},
}

func dictionaryFamilyOf(v catalog.Read, d *catalog.TSTemplate) dictionaryFamily {
	init, iok := v.Procedure(d.Init)
	lexize, lok := v.Procedure(d.Lexize)
	if !iok || !lok {
		return dictionaryFamilyUnavailable
	}
	simple := d.Init == (ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: 3725}) &&
		d.Lexize == (ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: 3726})
	synonym := d.Init == (ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: 3728}) &&
		d.Lexize == (ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: 3729})
	thesaurus := d.Init == (ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: 3740}) &&
		d.Lexize == (ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: 3741})
	ispell := d.Init == (ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: 3731}) &&
		d.Lexize == (ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: 3732})
	if simple || synonym || thesaurus || ispell {
		for _, p := range [2]*catalog.Procedure{init, lexize} {
			if p.Builtin == nil ||
				p.Builtin.Identity.ID != p.Address().ObjectID ||
				p.Builtin.Identity.Signature != p.Signature ||
				p.Builtin.Result != 2281 ||
				p.Result != 2281 ||
				p.Implementation != nil ||
				p.SQL != nil ||
				p.Foreign != nil {
				return dictionaryFamilyUnavailable
			}
			if err := ValidateProviderHeader(v, p, ids.ProcedureClassID); err != nil {
				return dictionaryFamilyUnavailable
			}
		}
		if synonym {
			return dictionaryFamilySynonym
		}
		if thesaurus {
			return dictionaryFamilyThesaurus
		}
		if ispell {
			return dictionaryFamilyIspell
		}
		return dictionaryFamilySimple
	}
	if init.SnowballHelper == catalog.SnowballInit && lexize.SnowballHelper == catalog.SnowballLexize {
		if catalog.ValidateSnowballHelper(v, init) != nil || catalog.ValidateSnowballHelper(v, lexize) != nil {
			return dictionaryFamilyUnavailable
		}
		return dictionaryFamilySnowball
	}
	if DictIntProviderOf(init) == StockDictInt && DictIntProviderOf(lexize) == StockDictInt {
		installation, ok := catalog.OriginInstallation(init)
		if !ok || !catalog.SameInstallation(lexize, installation) || init.Origin.Declaration != 0 || lexize.Origin.Declaration != 1 {
			return dictionaryFamilyUnavailable
		}
		return dictionaryFamilyInt
	}
	if DictXsynProviderOf(init) == StockDictXsyn && DictXsynProviderOf(lexize) == StockDictXsyn {
		installation, ok := catalog.OriginInstallation(init)
		if !ok || !catalog.SameInstallation(lexize, installation) || init.Origin.Declaration != 0 || lexize.Origin.Declaration != 1 {
			return dictionaryFamilyUnavailable
		}
		return dictionaryFamilyXsyn
	}
	if UnaccentProviderOf(init) != StockUnaccent || UnaccentProviderOf(lexize) != StockUnaccent {
		return dictionaryFamilyUnavailable
	}
	installation, ok := catalog.OriginInstallation(init)
	if !ok || !catalog.SameInstallation(lexize, installation) || init.Origin.Declaration != 2 || lexize.Origin.Declaration != 3 {
		return dictionaryFamilyUnavailable
	}
	return dictionaryFamilyUnaccent
}
