package schemacmds

import (
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/tablecmds"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// ScriptView holds Engine.Mu and uses the installer's existing unpublished
// candidate. It neither executes SQL recursively nor publishes an interim view.
func (h *extensionHost) ScriptView(owner authorization.PrincipalRef, namespace ids.ObjectAddress, declaration *parser.CreateView) (*catalog.Relation, error) {
	e := h.E
	auth := h.Auth
	auth.Catalog = e.StageRead(h.CatalogStage)
	auth.Recapture(auth.Catalog)
	auth.State.CurrentUser = owner
	auth = auth.WithScriptNamespace(namespace)
	ns := e.Catalog.Domain.Ref(auth.Catalog.Epoch(), namespace)
	if err := auth.CanUse(ns); err != nil {
		return nil, err
	}
	if err := auth.CheckCreate(ns); err != nil {
		return nil, err
	}
	// The manifest is owned by this call. Qualify only its destination; body
	// lookup uses the same ordinary namespace authority as all other bindings.
	declaration.Name = parser.ObjectName{
		Parts: []parser.Identifier{{Text: auth.Catalog.MustNamespace(namespace).Name()}, declaration.Name.Parts[len(declaration.Name.Parts)-1]},
	}
	old, err := view.CreateTarget(auth.View, auth, declaration, ns, ids.ObjectRef{})
	if err != nil {
		return nil, err
	}
	b, err := core.Describe(h.Op.Context(), e.AnalysisHost(h.Op), declaration, auth, ids.ObjectRef{}, sqltype.InputEnvironment{}, nil, nil)
	if err != nil {
		return nil, err
	}
	options, err := view.CheckCreate(auth.Catalog, declaration, b, old)
	if err != nil {
		return nil, err
	}
	host := tablecmds.NewTableHost(e, h.Op, h.CatalogStage)
	if err := view.StageCreate(host, auth, declaration, old, ns, b, options, false); err != nil {
		return nil, err
	}
	// The installer reowns after every new script view. TableHost has done so
	// when the stage vacated a name; this is the remaining case.
	if old == nil && h.CatalogStage.OldNameCount() == 0 {
		if err := e.ReownStagedTypeGenerationsLocked(h.CatalogStage); err != nil {
			return nil, err
		}
	}
	address := h.CatalogStage.LookupName(
		ids.NameKey{ClassID: ids.RelationClassID, Namespace: namespace, Name: declaration.Name.Parts[len(declaration.Name.Parts)-1].Text},
	)
	return e.StageRead(h.CatalogStage).MustRelation(address), nil
}
