package core

import (
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/sqltype"
)

func (e *Engine) IndexExpressionBinder(
	op *session.Operation,
	input sqltype.InputEnvironment,
	auth AuthorizationView,
	parent *catalog.Relation,
) *analyze.Binder {
	ref := e.Catalog.Domain.Ref(auth.Catalog.Epoch(), parent.Address())
	namespace := analyze.RelationNamespace(auth.Catalog, parent, ref, 0)
	binder := NewExpressionBinder(op.Context(), e, input, op, nil)
	binder.Consumer.IndexConsumer, binder.Params.NoParameters, binder.Query.Auth = true, true, &auth
	binder.Query.Namespace = &namespace
	binder.Query.Sources = []exec.Leaf{{Ref: ref, Relation: parent}}
	return binder
}
