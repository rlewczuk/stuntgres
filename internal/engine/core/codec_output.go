package core

import (
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/sqltype"
)

// plValueText is a reached PL output-function operation. Its borrowed callback
// is attached only while formatting this value, never to s.Output or a retained
// PL program. Ordinary scalar output remains the allocation-free inactive path.
func (s *StatementScope) plValueText(value sqltype.Value) (string, error) {
	output := s.Output
	e := s.Engine()
	if e.Sepgsql == nil || value.IsNull() || !sqltype.ContainsInstalledScalarIO(value.Type()) {
		return value.Type().OutputWithEnvironment(s.executionContext(), value, output)
	}
	e.Mu.Lock()
	auth, err := s.RoutineAuthorizationLocked()
	e.Mu.Unlock()
	if err != nil {
		return "", err
	}
	evaluation := exec.Context{EvalStatement: exec.EvalStatement{Context: s.executionContext(), Host: HostOf(s), Catalog: auth.Catalog}}
	output.TypeIO = &evaluation
	return value.Type().OutputWithEnvironment(s.executionContext(), value, output)
}

// validateCodecOutput is the last admission before exposing an encoded datum
// to a protocol/COPY sink. Detached codec work may have observed a predecessor
// which a peer replaced. No lock is held across the following external I/O.
func (s *StatementScope) validateCodecOutput() error {
	e := s.Engine()
	if e.Sepgsql == nil {
		return nil
	}
	if err := s.Active(); err != nil {
		return err
	}
	e.Mu.Lock()
	defer e.Mu.Unlock()
	if _, err := s.RoutineAuthorizationLocked(); err != nil {
		return err
	}
	return s.validateSepgsqlObservations(e.Catalog.State)
}
