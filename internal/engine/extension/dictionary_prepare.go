package extension

import (
	"context"
	"slices"
	"stuntgres/internal/engine/tsdict"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ddl"
	"stuntgres/internal/engine/expr"

	"stuntgres/internal/engine/ids"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// DictionaryPreparation retains semantic inputs, not authorization decisions.
// Compilation consumes shipped data without holding the engine catalog mutex.
type DictionaryPreparation struct {
	Template  *catalog.TSTemplate
	Original  *catalog.TSDictionary
	Namespace catalog.Descriptor
	Options   []catalog.DictionaryOption
	Runtime   catalog.DictionaryRuntime
	Catalog   catalog.Read
	Thesaurus *thesaurusInput
	Files     *tsdict.DictionaryFiles
}

func dictionaryCreateInputs(h ddl.Host, auth ddl.Authority, s *parser.CreateDictionary) (*catalog.TSTemplate, []catalog.DictionaryOption, error) {
	var template *catalog.TSTemplate
	options := make([]catalog.DictionaryOption, 0, len(s.Options))
	for _, o := range s.Options {
		if o.Name.Text == "template" {
			if !o.Supplied {
				return nil, nil, dictionaryError("42601", "template requires a parameter")
			}
			source := o.Source
			if source == nil {
				source = &parser.ObjectName{Parts: []parser.Identifier{{Text: o.Value}}}
			}
			raw, err := dictionaryLookup(h, auth, *source, ids.TSTemplateClassID)
			if err != nil {
				return nil, nil, err
			}
			template = raw.(*catalog.TSTemplate)
		} else {
			options = append(options, dictionaryOption(o))
		}
	}
	if template == nil {
		return nil, nil, dictionaryError("42P17", "text search template is required")
	}
	return template, options, nil
}

func PrepareDictionary(h DictionaryHost, auth ddl.Authority, stmt parser.Statement) (DictionaryPreparation, error) {
	p := DictionaryPreparation{Catalog: h.StageRead(), Files: h.DictionaryFiles()}
	switch s := stmt.(type) {
	case *parser.CreateDictionary:
		ns, current, err := h.CreationNamespace(auth, s.Name)
		if err != nil {
			return p, err
		}
		auth = current
		if err = h.CheckCreateIn(auth, ns); err != nil {
			return p, err
		}
		p.Namespace = h.StageRead().Get(ns.Address)
		template, options, err := dictionaryCreateInputs(h, auth, s)
		if err != nil {
			return p, err
		}
		p.Template = template
		p.Options = options
	case *parser.AlterDictionary:
		raw, err := dictionaryLookup(h, auth, s.Name, ids.TSDictionaryClassID)
		if err != nil {
			return p, err
		}
		p.Original = raw.(*catalog.TSDictionary)
		if err = dictionaryAlterAuthority(h, auth, p.Original, s); err != nil {
			return p, err
		}
		p.Namespace = h.StageRead().Get(p.Original.Namespace())
		if s.Action != parser.AlterDictionaryActionOptions {
			return p, nil
		}
		template, ok := h.StageRead().TSTemplate(p.Original.Template)
		if !ok {
			return p, InvalidProviderDescriptor()
		}
		p.Template = template
		p.Options = MergeDictionaryOptions(p.Original.Options, dictionaryOptions(s.Options))
	}
	if p.Template != nil {
		var err error
		p.Thesaurus, err = CaptureThesaurusInput(h, auth, p.Template, p.Options)
		if err != nil {
			return p, err
		}
	}
	return p, nil
}

// DictionaryCompiler is borrowed only for detached compilation. Preparations
// retain immutable semantic inputs, never a session or callback authority.
type DictionaryCompiler interface {
	EnterPreparedDictionaryInit(*DictionaryPreparation) (sqltype.RoutineBodyToken, access.SepgsqlObservationMark, error)
	BorrowDictionaryNormalizer(context.Context, *DictionaryPreparation) expr.DictionaryLexizer
	AbortDictionaryInitialization(access.SepgsqlObservationMark)
}

func (p *DictionaryPreparation) Compile(ctx context.Context, host DictionaryCompiler) (err error) {
	if err = ctx.Err(); err != nil {
		return err
	}
	if p.Template == nil {
		return ctx.Err()
	}
	token, mark, err := host.EnterPreparedDictionaryInit(p)
	if err != nil {
		return err
	}
	defer func() {
		token.Leave()
		if err != nil {
			host.AbortDictionaryInitialization(mark)
		}
	}()
	if p.Thesaurus != nil {
		p.Runtime, err = p.Thesaurus.Compile(ctx, host.BorrowDictionaryNormalizer(ctx, p))
		if err == nil {
			err = ctx.Err()
		}
		return err
	}
	p.Runtime, err = CompileDictionary(ctx, p.Catalog, p.Template, p.Options, p.Files)
	if err == nil {
		err = ctx.Err()
	}
	return err
}
func (p *DictionaryPreparation) Current(view catalog.Read) bool {
	if !p.Thesaurus.Current(view) {
		return false
	}
	if p.Thesaurus != nil {
		for _, address := range [2]ids.ObjectAddress{p.Thesaurus.Template.Init, p.Thesaurus.Template.Lexize} {
			if view.Get(address) != p.Catalog.Get(address) {
				return false
			}
		}
	}
	if p.Template != nil {
		if err := (CatalogProvider{Class: ids.TSTemplateClassID}).Validate(view, p.Template); err != nil {
			return false
		}
		for _, address := range [2]ids.ObjectAddress{p.Template.Init, p.Template.Lexize} {
			if address != (ids.ObjectAddress{}) && view.Get(address) != p.Catalog.Get(address) {
				return false
			}
		}
		if dictionaryCapability(view, p.Template) != dictionaryCapability(p.Catalog, p.Template) {
			return false
		}
	}
	return (p.Template == nil || view.Get(p.Template.Address()) == p.Template) &&
		(p.Original == nil || view.Get(p.Original.Address()) == p.Original) &&
		(p.Namespace == nil || view.Get(p.Namespace.Address()) == p.Namespace)
}

type preparedDictionaryHost struct {
	DictionaryHost
	preparation *DictionaryPreparation
}

func (p *DictionaryPreparation) Host(h DictionaryHost) DictionaryHost {
	return preparedDictionaryHost{h, p}
}
func initializeDictionary(
	h DictionaryHost,
	auth ddl.Authority,
	template *catalog.TSTemplate,
	options []catalog.DictionaryOption,
) (catalog.DictionaryRuntime, error) {
	if prepared, ok := h.(preparedDictionaryHost); ok {
		p := prepared.preparation
		if p.Template != template || p.Runtime == nil || !slices.Equal(p.Options, options) {
			return nil, ids.ErrCatalogReplaced
		}
		if p.Thesaurus != nil {
			current, err := CaptureThesaurusInput(h, auth, template, options)
			if err != nil {
				return nil, err
			}
			if current.SourceError != nil {
				return nil, current.SourceError
			}
			if current.Normalizer != p.Thesaurus.Normalizer || !p.Thesaurus.Current(h.StageRead()) {
				return nil, ids.ErrCatalogReplaced
			}
			for _, descriptor := range []catalog.Descriptor{
				p.Thesaurus.Normalizer,
				p.Thesaurus.Template,
				p.Catalog.Get(p.Thesaurus.Normalizer.Namespace()),
				p.Catalog.Get(p.Thesaurus.Template.Init),
				p.Catalog.Get(p.Thesaurus.Template.Lexize),
			} {
				if descriptor != nil {
					h.AddDomainBase(descriptor)
				}
			}
		}
		return p.Runtime, h.Context().Err()
	}
	return CompileDictionary(h.Context(), h.StageRead(), template, options, h.DictionaryFiles())
}
