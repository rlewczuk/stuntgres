package core

import "stuntgres/internal/engine/index"

func (h *statementHost) CapturePageinspectPresentationLocked(auth AuthorizationView) (index.Presentation, error) {
	scope := h.scope()
	// The declared TEXT output doesn't advertise the nested reg* and ACL
	// formatters used when rendering the stored datums.
	if err := scope.Engine().CaptureCommentSnapshotLocked(scope); err != nil {
		return index.Presentation{}, err
	}
	path, err := auth.ReferencePath()
	if err != nil {
		return index.Presentation{}, err
	}
	return index.Presentation{Pretty: true, Path: path, Temporary: temporaryNamespace(auth), Output: scope.Output}, nil
}
