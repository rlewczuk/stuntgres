package core

import (
	"context"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core/tsearch"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/regobj"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/fts"
	"stuntgres/internal/sqltype"
)

// The text-search runtime's host is the statement host; AuthorizationView is
// its authority. Operation, Environments, PendingCatalog, the nested-SQL
// capability and the Engine.Mu pair are shared with exec.Host and the EXPLAIN
// renderer.
var _ tsearch.Host[AuthorizationView] = (*statementHost)(nil)

func (h *statementHost) ActivateRuntime(ctx context.Context) context.Context {
	return h.scope().ActivateRuntime(ctx)
}

func (h *statementHost) PrivateCatalogLocked(changes *session.Journal) catalog.Read {
	return h.scope().Engine().PrivateCatalogLocked(changes)
}

func (h *statementHost) AuthorizationLocked() (AuthorizationView, error) {
	s := h.scope()
	return s.Engine().AuthorizationLocked(s.Op)
}

func (h *statementHost) TextSearchInputLocked() (catalog.Read, regobj.TextSearchInput, error) {
	s := h.scope()
	auth, err := s.namespaceAuthorizationLocked(s.Engine())
	if err != nil {
		return catalog.Read{}, regobj.TextSearchInput{}, err
	}
	return auth.Catalog, regobj.NewTextSearchInput(inputCapture(auth, nil)), nil
}

func (h *statementHost) DictionaryHost() extension.DictionaryHost {
	s := h.scope()
	return DDLHost{E: s.Engine(), Op: s.Op}
}

func (h *statementHost) DictionaryMemos() *tsearch.DictionaryMemos {
	if payload := PayloadOf(h.Op.Session); payload != nil {
		return &payload.dictionaryMemos
	}
	return nil
}

// Recaptured returns v over view: the value form of View.Recapture.
func (v AuthorizationView) Recaptured(view catalog.Read) AuthorizationView {
	v.Recapture(view)
	return v
}

// functionHost serves the functions text-search runtime interfaces. Text
// search keeps no state of its own, so each method enters the runtime with
// the statement host.

func (h *functionHost) ConvertTextSearch(ctx context.Context, kind fts.ConversionKind, explicit bool, value sqltype.Value, text string, result *sqltype.Descriptor) (sqltype.Value, error) {
	return tsearch.Convert[AuthorizationView](h.host(), ctx, kind, explicit, value, text, result)
}

func (h *functionHost) ConvertJSONTextSearch(ctx context.Context, explicit bool, config, document, filter sqltype.Value, filtered bool, result *sqltype.Descriptor) (sqltype.Value, error) {
	return tsearch.ConvertJSON[AuthorizationView](h.host(), ctx, explicit, config, document, filter, filtered, result)
}

func (h *functionHost) CurrentTextSearchConfig(ctx context.Context, result *sqltype.Descriptor) (sqltype.Value, error) {
	return tsearch.CurrentConfig[AuthorizationView](h.host(), ctx, result)
}

func (h *functionHost) HeadlineTextSearch(ctx context.Context, explicit bool, config, document, query, options sqltype.Value, result *sqltype.Descriptor) (sqltype.Value, error) {
	return tsearch.Headline[AuthorizationView](h.host(), ctx, explicit, config, document, query, options, result)
}

func (h *functionHost) StatTextSearch(ctx context.Context, text, weights string, result *sqltype.Descriptor) ([]sqltype.Value, error) {
	return tsearch.Stat[AuthorizationView](h.host(), ctx, text, weights, result)
}

func (h *functionHost) RewriteQuerySQL(query sqltype.Value, text string, result *sqltype.Descriptor) (sqltype.Value, error) {
	return tsearch.Rewrite[AuthorizationView](h.host(), query, text, result)
}

func (h *functionHost) LexizeDictionary(value sqltype.Value, text string, result *sqltype.Descriptor) (sqltype.Value, error) {
	return tsearch.Lexize[AuthorizationView](h.host(), value, text, result)
}

func (h *functionHost) UnaccentText(procedure ids.ObjectRef, dictionary sqltype.Value, input string, result *sqltype.Descriptor) (sqltype.Value, error) {
	return tsearch.Unaccent[AuthorizationView](h.host(), procedure, dictionary, input, result)
}

func (h *functionHost) ResolveFTSParser(value sqltype.Value) (fts.ParserRuntime, error) {
	return tsearch.ResolveParser[AuthorizationView](h.host(), value)
}
