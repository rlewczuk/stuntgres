package core

import (
	"errors"
	"fmt"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/session"
)

// clusterAdmission methods are leaf operations: the caller holds Admission.Mu.
// They acquire no locks, invoke no callbacks and perform no I/O.

func (a *clusterAdmission) count(target *Engine) int {
	return a.entries[target]
}

func (a *clusterAdmission) principalCount(ref authorization.PrincipalRef) int {
	return a.principals[ref]
}

func (a *clusterAdmission) reserve(admission *DatabaseAdmission) {
	if a.entries == nil {
		a.entries = make(map[*Engine]int)
	}
	a.entries[admission.target]++
	if a.principals == nil {
		a.principals = make(map[authorization.PrincipalRef]int)
	}
	a.principals[admission.principal]++
	admission.previous = a.tail
	if a.tail != nil {
		a.tail.next = admission
	} else {
		a.head = admission
	}
	a.tail = admission
}

func (a *clusterAdmission) unlink(admission *DatabaseAdmission) {
	if admission.previous != nil {
		admission.previous.next = admission.next
	} else {
		a.head = admission.next
	}
	if admission.next != nil {
		admission.next.previous = admission.previous
	} else {
		a.tail = admission.previous
	}
	admission.previous, admission.next = nil, nil
}

// release removes an admission from the owning cohort and accounting, and
// returns its still-registered lock ticket for the caller to end unlocked.
func (a *clusterAdmission) release(admission *DatabaseAdmission) *lock.Ticket {
	admission.state = 2
	admission.owner = nil
	a.unlink(admission)
	a.entries[admission.target]--
	if a.entries[admission.target] == 0 {
		delete(a.entries, admission.target)
	}
	a.principals[admission.principal]--
	if a.principals[admission.principal] == 0 {
		delete(a.principals, admission.principal)
	}
	ticket := admission.ticket
	admission.ticket = nil
	return ticket
}

// revoke marks an abandoned admission terminal for FORCE retirement, removes it
// from the cohort and accounting, and returns its ticket for unlocked cleanup.
func (a *clusterAdmission) revoke(admission *DatabaseAdmission) *lock.Ticket {
	admission.state = 2
	admission.revoked = true
	admission.owner = nil
	a.unlink(admission)
	a.entries[admission.target]--
	if a.entries[admission.target] == 0 {
		delete(a.entries, admission.target)
	}
	a.principals[admission.principal]--
	if a.principals[admission.principal] == 0 {
		delete(a.principals, admission.principal)
	}
	ticket := admission.ticket
	admission.ticket = nil
	return ticket
}

func (a *clusterAdmission) visitTarget(target *Engine, visit func(*DatabaseAdmission) error) error {
	for admission := a.head; admission != nil; admission = admission.next {
		if admission.target != target {
			continue
		}
		if err := visit(admission); err != nil {
			return err
		}
	}
	return nil
}

func (a *clusterAdmission) submit(admission *DatabaseAdmission) error {
	if admission.revoked {
		return databaseAdmissionError("3D000", fmt.Sprintf(`database "%s" does not exist`, admission.name))
	}
	if admission.state != 0 {
		return errors.New("stuntgres: database admission already submitted or released")
	}
	admission.state = 1
	return nil
}

func (a *clusterAdmission) claim(admission *DatabaseAdmission, owner *session.Session, locks *lock.Manager) error {
	var err error
	if admission.state != 1 || admission.owner != nil {
		err = errDatabaseRetired
	}
	if admission.revoked {
		err = databaseAdmissionError("3D000", fmt.Sprintf(`database "%s" does not exist`, admission.name))
	}
	if err != nil {
		return err
	}
	admission.owner = owner
	owner.Advisory.Ticket, owner.Advisory.Locks = admission.ticket, locks
	admission.ticket = nil
	return nil
}
