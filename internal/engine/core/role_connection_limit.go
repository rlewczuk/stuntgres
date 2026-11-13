package core

import (
	"stuntgres/internal/engine/authorization"
)

// The caller holds cluster metadata. Canonical admission accounting includes
// reserved, initializing, live and ending physical connections across targets.
// Session publication and SET ROLE never change the retained login principal.
func (e *Engine) roleSessionCountLocked(ref authorization.PrincipalRef) int {
	e.Cluster.Admission.Mu.Lock()
	defer e.Cluster.Admission.Mu.Unlock()
	return e.Cluster.Admission.principals[ref]
}
