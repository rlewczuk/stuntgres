package core

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/proc"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/sqltype"
	"stuntgres/internal/util"
)

// plTriggerRelation resolves the firing relation's row type and names for
// proc.NewPLTriggerFrame.
func plTriggerRelation(read catalog.Read, relation *catalog.Relation) (proc.PLTriggerRelation, error) {
	shape, ok := read.LookupType(relation.RowType)
	if !ok {
		return proc.PLTriggerRelation{}, fmt.Errorf("stuntgres: missing trigger relation row type")
	}
	ns, ok := read.Get(relation.Namespace()).(*catalog.Namespace)
	if !ok {
		return proc.PLTriggerRelation{}, fmt.Errorf("stuntgres: missing trigger namespace")
	}
	return proc.PLTriggerRelation{Shape: shape, OID: uint32(relation.Address().ObjectID), Name: relation.Name(), Namespace: ns.Name()}, nil
}

// invokePLTrigger is reached only by the admitted trigger payload entry, never
// by ordinary SQL routine dispatch. Its caller owns routine safety depth and live provenance.
func (s *StatementScope) invokePLTrigger(
	d *catalog.Procedure,
	f *proc.PLFrame,
	read catalog.Read,
	relation *catalog.Relation,
	trigger stored.TriggerParts,
) (value sqltype.Value, err error) {
	s.triggers.enter()
	defer s.triggers.leave()
	previousAtomic := s.invocation.atomic
	s.invocation.atomic = true
	defer func() { s.invocation.atomic = previousAtomic }()
	leaveEnvironment, err := s.enterRoutineEnvironment(d)
	if err != nil {
		return value, err
	}
	defer func() { err = leaveEnvironment(err) }()
	leavePolicy := s.activateRoutineCommandPolicy(d, false)
	defer leavePolicy()
	diagnosticIdentity, err := s.plDiagnosticIdentityFor(d, read)
	if err != nil {
		return sqltype.Value{}, err
	}
	defer s.pushPLDiagnostic(diagnosticIdentity)()
	stats := s.beginStatsFunction(read.CatalogOwner().Domain.Ref(read.Epoch(), d.Address()), statsFunctionLanguage(d), false)
	defer util.FinishDeferred(&err, func(err error) error { return s.finishStatsFunction(stats, err) })
	interval := s.autoExp.beginTriggerInterval(trigger.OID, trigger.Name, relation.Name())
	defer interval.end()
	if err := s.refreshPLPresentation(); err != nil {
		return sqltype.Value{}, err
	}
	run := s.newPLRun(d, f, read)
	run.Host.(*plHost).trigger = uint32(trigger.OID)
	return run.Trigger(relation.RowType)
}
