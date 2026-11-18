package core

import (
	"context"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core/tsearch"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/regobj"
	"stuntgres/internal/engine/session"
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

// TextSearch is the text-search runtime over the statement host; ts_stat
// (StatTextSearch) and ts_debug stay on the function host with
// functions.FTSInspectionRuntime.
func (h *functionHost) TextSearch() functions.TextSearchRuntime { return tsearch.RuntimeOf(h.host()) }

func (h *functionHost) StatTextSearch(ctx context.Context, text, weights string, result *sqltype.Descriptor) ([]sqltype.Value, error) {
	return tsearch.Stat(h.host(), ctx, text, weights, result)
}

func (h *functionHost) UnaccentText(procedure ids.ObjectRef, dictionary sqltype.Value, input string, result *sqltype.Descriptor) (sqltype.Value, error) {
	return tsearch.Unaccent(h.host(), procedure, dictionary, input, result)
}
