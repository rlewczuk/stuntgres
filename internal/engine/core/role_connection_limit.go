package core

import (
	"stuntgres/internal/engine/authorization"
)

// The caller holds cluster metadata. Canonical admission accounting includes
// reserved, initializing, live and ending physical connections across targets.
// Session publication and SET ROLE never change the retained login principal.
func (cluster *DatabaseCluster) roleSessionCountLocked(ref authorization.PrincipalRef) int {
	cluster.Admission.Mu.Lock()
	defer cluster.Admission.Mu.Unlock()
	return cluster.Admission.principalCount(ref)
}
