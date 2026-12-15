package core

import (
	"context"
	"fmt"

	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/sqltype"
)

var _ interface {
	exec.IsnRuntime
	exec.PgTrgmRuntime
	exec.ExtensionPathsRuntime
} = (*statementHost)(nil)

func (h *statementHost) OpenExtensionPaths(ctx context.Context, n plan.ExtensionPathsExpr, name string) ([]sqltype.Value, error) {
	scope := h.scope()
	if scope.Inquiry.CommentCatalog.State() == nil {
		return nil, fmt.Errorf("stuntgres: missing extension paths snapshot")
	}
	return extension.UpdatePathRows(ctx, scope.Engine().Catalog.Extensions, name, n.Usage.Type)
}
