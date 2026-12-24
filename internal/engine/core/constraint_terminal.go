package core

// Admission is already owned by terminal control. Borrow only the active
// operation-to-scope binding: do not start a statement or rearm its timeout.
// Keep it through publication so nested SQL and DDL see this exact Stage and
// catalog journal, then restore any suspended/finished caller's lease.
func (s *StatementScope) borrowTerminalOperation() func() {
	op, sess := s.Op, s.Op.Session
	sess.Mu.Lock()
	previous, finished := op.Lease, op.SQLFinished
	if previous == &s.lease {
		sess.Mu.Unlock()
		return func() {}
	}
	s.lease.TimeoutRef = s.TxRef
	op.Lease, op.SQLFinished = &s.lease, false
	sess.Mu.Unlock()
	return func() {
		sess.Mu.Lock()
		op.Lease, op.SQLFinished = previous, finished
		sess.Mu.Unlock()
	}
}

// Dispose terminal evaluator resources without ordinary segment completion or
// another publication. Admitted controls call this before releasing admission;
// native Commit calls it for its borrowed scope. No owner/engine mutex is held.
func (s *StatementScope) releaseTerminalScope() {
	for _, program := range s.rls.programs {
		program.Close()
	}
	if s.View != nil {
		s.View.Release()
		s.View = nil
	}
	s.partitionsSlot.ReleaseValidationView()
	s.partitionsSlot.DropPrograms()
	s.Domains.endAdmission()
	s.Inheritance.endStatement()
	s.afterTriggers, s.indexesSlot, s.foreignKeyActionsSlot = nil, nil, nil
	s.triggers.constraints = nil
	s.receipts.reset()
	s.rls.programs, s.rls.active = nil, nil
	s.RoutineAuth, s.ForeignKeyActionAuth = AuthorizationView{}, nil
	s.RoutineDependencies = nil
	s.Stage.Rows, s.Stage.Deletes, s.Stage.Stats = nil, nil, nil
	s.Stage.DiscardedHeaps = nil
	s.OwnWrites, s.OwnDeletes = nil, nil
	s.InstallCatalog(nil)
	s.CatalogAuthority = nil
	s.snap.current = nil
	s.QuerySources, s.QueryLockContext = nil, nil
	s.LockTicket = nil
	s.tupleAdmissions = nil
	if s.authority != nil {
		s.authority.Host = nil
	}
	s.Finished = true
}
