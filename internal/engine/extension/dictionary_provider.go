package extension

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"stuntgres/internal/engine/tsdict"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqlstate"
)

func dictionaryError(code, message string) error {
	return sqlstate.New(code, message)
}

func SimpleTemplate(d *catalog.TSTemplate) bool {
	return d != nil &&
		d.Address() == (ids.ObjectAddress{ClassID: ids.TSTemplateClassID, ObjectID: 3727}) &&
		d.Implementation == nil &&
		d.Init == (ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: 3725}) &&
		d.Lexize == (ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: 3726})
}

// CompileDictionary compiles immutable execution state before catalog publication.
func CompileDictionary(
	ctx context.Context,
	view catalog.Read,
	template *catalog.TSTemplate,
	options []catalog.DictionaryOption,
	files *tsdict.DictionaryFiles,
) (catalog.DictionaryRuntime, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if template == nil {
		return nil, InvalidProviderDescriptor()
	}
	if err := (CatalogProvider{Class: ids.TSTemplateClassID}).Validate(view, template); err != nil {
		return nil, err
	}
	if template.Init == (ids.ObjectAddress{}) && len(options) != 0 {
		return nil, dictionaryError("42601", fmt.Sprintf(`text search template "%s" does not accept options`, template.Name()))
	}
	return dictionaryFamilyHandlers[dictionaryFamilyOf(view, template)].compile(ctx, view, template, options, files)
}

func compileUnsupportedDictionary(
	ctx context.Context,
	view catalog.Read,
	template *catalog.TSTemplate,
	options []catalog.DictionaryOption,
	files *tsdict.DictionaryFiles,
) (catalog.DictionaryRuntime, error) {
	return nil, dictionaryError("0A000", fmt.Sprintf(`native dictionary callback execution is not supported for text search template "%s"`, template.Name()))
}

func compileXsynDictionary(
	ctx context.Context,
	view catalog.Read,
	template *catalog.TSTemplate,
	options []catalog.DictionaryOption,
	files *tsdict.DictionaryFiles,
) (catalog.DictionaryRuntime, error) {
	settings, err := xsynDictionaryOptions(options)
	if err != nil {
		return nil, err
	}
	runtime, err := settings.compile(ctx)
	if err != nil {
		return nil, err
	}
	return runtime, nil
}

func compileIntDictionary(
	ctx context.Context,
	view catalog.Read,
	template *catalog.TSTemplate,
	options []catalog.DictionaryOption,
	files *tsdict.DictionaryFiles,
) (catalog.DictionaryRuntime, error) {
	maxlen, rejectlong, absval, err := intDictionaryOptions(options)
	if err != nil {
		return nil, err
	}
	return tsdict.NewIntDictionary(maxlen, rejectlong, absval), nil
}

func compileSnowballDictionary(
	ctx context.Context,
	view catalog.Read,
	template *catalog.TSTemplate,
	options []catalog.DictionaryOption,
	files *tsdict.DictionaryFiles,
) (catalog.DictionaryRuntime, error) {
	return compileSnowballOptions(ctx, options)
}

func compileSynonymDictionary(
	ctx context.Context,
	view catalog.Read,
	template *catalog.TSTemplate,
	options []catalog.DictionaryOption,
	files *tsdict.DictionaryFiles,
) (catalog.DictionaryRuntime, error) {
	resource, sensitive, err := synonymOptions(options)
	if err != nil {
		return nil, err
	}
	return tsdict.CompileSynonymDictionary(ctx, resource, sensitive)
}

func compileIspellDictionary(
	ctx context.Context,
	view catalog.Read,
	template *catalog.TSTemplate,
	options []catalog.DictionaryOption,
	files *tsdict.DictionaryFiles,
) (catalog.DictionaryRuntime, error) {
	return compileIspell(ctx, files, options)
}

func compileSimpleDictionary(
	ctx context.Context,
	view catalog.Read,
	template *catalog.TSTemplate,
	options []catalog.DictionaryOption,
	files *tsdict.DictionaryFiles,
) (catalog.DictionaryRuntime, error) {
	accept, stopwords, err := simpleOptions(options)
	if err != nil {
		return nil, err
	}
	return tsdict.CompileSimpleDictionary(ctx, accept, stopwords)
}

func compileUnaccentDictionary(
	ctx context.Context,
	view catalog.Read,
	template *catalog.TSTemplate,
	options []catalog.DictionaryOption,
	files *tsdict.DictionaryFiles,
) (catalog.DictionaryRuntime, error) {
	rules := false
	var runtime catalog.DictionaryRuntime
	for _, o := range options {
		if o.Name != "rules" {
			return nil, dictionaryError("22023", fmt.Sprintf(`unrecognized Unaccent parameter: "%s"`, o.Name))
		}
		if rules {
			return nil, dictionaryError("22023", "multiple Rules parameters")
		}
		rules = true
		if !o.Supplied {
			return nil, dictionaryError("42601", "rules requires a parameter")
		}
		var err error
		runtime, err = functions.CompileUnaccentDictionary(ctx, o.Value)
		if err != nil {
			return nil, err
		}
	}
	if !rules {
		return nil, dictionaryError("22023", "missing Rules parameter")
	}
	return runtime, nil
}

func simpleOptions(options []catalog.DictionaryOption) (bool, string, error) {
	accept, stopwords := true, ""
	seenAccept, seenStopwords := false, false
	for _, o := range options {
		switch o.Name {
		case "accept":
			if seenAccept {
				return false, "", dictionaryError("22023", "multiple Accept parameters")
			}
			seenAccept = true
			if !o.Supplied {
				continue
			}
			if o.Numeric {
				n, err := strconv.ParseInt(o.Value, 10, 32)
				if err != nil || n != 0 && n != 1 {
					return false, "", dictionaryError("42601", "accept requires a Boolean value")
				}
				accept = n == 1
			} else {
				switch {
				case strings.EqualFold(o.Value, "true"), strings.EqualFold(o.Value, "on"):
					accept = true
				case strings.EqualFold(o.Value, "false"), strings.EqualFold(o.Value, "off"):
					accept = false
				default:
					return false, "", dictionaryError("42601", "accept requires a Boolean value")
				}
			}
		case "stopwords":
			if seenStopwords {
				return false, "", dictionaryError("22023", "multiple StopWords parameters")
			}
			seenStopwords = true
			if !o.Supplied {
				return false, "", dictionaryError("42601", "stopwords requires a parameter")
			}
			stopwords = o.Value
		default:
			return false, "", dictionaryError("22023", fmt.Sprintf(`unrecognized simple dictionary parameter: "%s"`, o.Name))
		}
	}
	return accept, stopwords, nil
}

func synonymOptions(options []catalog.DictionaryOption) (string, bool, error) {
	resource, sensitive, supplied := "", false, false
	for _, o := range options {
		switch o.Name {
		case "synonyms":
			if !o.Supplied {
				return "", false, dictionaryError("42601", "synonyms requires a parameter")
			}
			resource, supplied = o.Value, true
		case "casesensitive":
			// Bare CREATE reaches serialization only after successful init.
			// Bare ALTER options have already been removed by the merger.
			sensitive = true
			if !o.Supplied {
				continue
			}
			if o.Numeric {
				n, err := strconv.ParseInt(o.Value, 10, 32)
				if err != nil || n != 0 && n != 1 {
					return "", false, dictionaryError("42601", "casesensitive requires a Boolean value")
				}
				sensitive = n == 1
			} else {
				switch {
				case strings.EqualFold(o.Value, "true"), strings.EqualFold(o.Value, "on"):
					sensitive = true
				case strings.EqualFold(o.Value, "false"), strings.EqualFold(o.Value, "off"):
					sensitive = false
				default:
					return "", false, dictionaryError("42601", "casesensitive requires a Boolean value")
				}
			}
		default:
			return "", false, dictionaryError("22023", fmt.Sprintf(`unrecognized synonym parameter: "%s"`, o.Name))
		}
	}
	if !supplied {
		return "", false, dictionaryError("22023", "missing Synonyms parameter")
	}
	return resource, sensitive, nil
}

// MergeDictionaryOptions implements PostgreSQL's remove-then-append ALTER order.
func MergeDictionaryOptions(old, changes []catalog.DictionaryOption) []catalog.DictionaryOption {
	result := slices.Clone(old)
	for _, change := range changes {
		result = slices.DeleteFunc(result, func(o catalog.DictionaryOption) bool { return o.Name == change.Name })
		if change.Supplied {
			result = append(result, change)
		}
	}
	return result
}

func validateDictionary(v catalog.Read, d *catalog.TSDictionary) error {
	template, ok := v.TSTemplate(d.Template)
	if !ok || d.Runtime == nil || d.Owner.ID() == 0 {
		return InvalidProviderDescriptor()
	}
	if v.CatalogOwner() == nil || v.CatalogOwner().Principals == nil || d.Owner != v.CatalogOwner().Principals.Principal(d.Owner.ID()) {
		return InvalidProviderDescriptor()
	}
	if err := (CatalogProvider{Class: ids.TSTemplateClassID}).Validate(v, template); err != nil {
		return err
	}
	for _, option := range d.Options {
		if !option.Supplied {
			return InvalidProviderDescriptor()
		}
	}
	return dictionaryFamilyHandlers[dictionaryFamilyOf(v, template)].validate(template, d)
}

func validateUnavailableDictionary(template *catalog.TSTemplate, d *catalog.TSDictionary) error {
	return InvalidProviderDescriptor()
}

func validateSimpleDictionary(template *catalog.TSTemplate, d *catalog.TSDictionary) error {
	runtime, ok := d.Runtime.(*tsdict.SimpleDictionary)
	accept, stopwords, err := simpleOptions(d.Options)
	if !ok || err != nil || !runtime.Configured(accept, stopwords) || d.Implementation != nil {
		return InvalidProviderDescriptor()
	}
	return nil
}

func validateSynonymDictionary(template *catalog.TSTemplate, d *catalog.TSDictionary) error {
	runtime, ok := d.Runtime.(*tsdict.SynonymDictionary)
	resource, sensitive, err := synonymOptions(d.Options)
	if !ok || err != nil || !runtime.Configured(resource, sensitive) || d.Implementation != nil {
		return InvalidProviderDescriptor()
	}
	return nil
}

func validateSnowballDictionary(template *catalog.TSTemplate, d *catalog.TSDictionary) error {
	runtime, ok := d.Runtime.(*tsdict.SnowballDictionary)
	language, stopwords := "", ""
	seenLanguage, seenStopwords := false, false
	for _, option := range d.Options {
		switch option.Name {
		case "language":
			if seenLanguage {
				return InvalidProviderDescriptor()
			}
			seenLanguage, language = true, option.Value
		case "stopwords":
			if seenStopwords {
				return InvalidProviderDescriptor()
			}
			seenStopwords, stopwords = true, option.Value
		default:
			return InvalidProviderDescriptor()
		}
	}
	if !ok || !seenLanguage || !runtime.Configured(language, stopwords) || d.Implementation != nil {
		return InvalidProviderDescriptor()
	}
	return nil
}

func validateIspellDictionary(template *catalog.TSTemplate, d *catalog.TSDictionary) error {
	runtime, ok := d.Runtime.(*tsdict.IspellDictionary)
	names, err := ispellOptions(d.Options, nil)
	if !ok || err != nil || !runtime.Configured(names[0], names[1], names[2]) || d.Implementation != nil {
		return InvalidProviderDescriptor()
	}
	return nil
}

func validateIntDictionary(template *catalog.TSTemplate, d *catalog.TSDictionary) error {
	runtime, ok := d.Runtime.(*tsdict.IntDictionary)
	maxlen, rejectlong, absval, err := intDictionaryOptions(d.Options)
	if !ok || err != nil || !runtime.Configured(maxlen, rejectlong, absval) {
		return InvalidProviderDescriptor()
	}
	if d.Implementation != nil || d.Origin != nil {
		installation, installed := catalog.OriginInstallation(d)
		if !installed ||
			DictIntDictionaryProviderOf(d) != StockDictInt ||
			d.Origin.Declaration != 3 ||
			installation.Implementation != StockDictInt ||
			!catalog.SameInstallation(template, installation) {
			return InvalidProviderDescriptor()
		}
	}
	return nil
}

func validateXsynDictionary(template *catalog.TSTemplate, d *catalog.TSDictionary) error {
	runtime, ok := d.Runtime.(*tsdict.XsynDictionary)
	settings, err := xsynDictionaryOptions(d.Options)
	if !ok || err != nil || !settings.configured(runtime) {
		return InvalidProviderDescriptor()
	}
	if d.Implementation != nil || d.Origin != nil {
		installation, installed := catalog.OriginInstallation(d)
		if !installed ||
			DictXsynDictionaryProviderOf(d) != StockDictXsyn ||
			d.Origin.Declaration != 3 ||
			installation.Implementation != StockDictXsyn ||
			!catalog.SameInstallation(template, installation) {
			return InvalidProviderDescriptor()
		}
	}
	return nil
}

func validateUnaccentDictionary(template *catalog.TSTemplate, d *catalog.TSDictionary) error {
	if d.Runtime != functions.StockUnaccent {
		return InvalidProviderDescriptor()
	}
	if len(d.Options) != 1 || d.Options[0].Name != "rules" || !d.Options[0].Supplied || d.Options[0].Value != "unaccent" {
		return InvalidProviderDescriptor()
	}
	installation, installed := catalog.OriginInstallation(d)
	if d.Implementation != nil &&
		(!installed ||
			UnaccentDictionaryProviderOf(d) != StockUnaccent ||
			d.Origin.Declaration != 5 ||
			installation.Implementation != StockUnaccent ||
			!catalog.SameInstallation(template, installation)) {
		return InvalidProviderDescriptor()
	}
	return nil
}

func validateThesaurusDictionary(template *catalog.TSTemplate, d *catalog.TSDictionary) error {
	runtime, ok := d.Runtime.(*functions.ThesaurusDictionary)
	resource, _, err := thesaurusOptions(d.Options)
	if !ok || err != nil || !runtime.Configured(resource) || d.Implementation != nil {
		return InvalidProviderDescriptor()
	}
	return nil
}
