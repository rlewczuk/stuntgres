package core

import (
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/plan"
)

// Borrow actual invocation artifacts without creating a replacement graph.
func AutoExplainWitnessForTest(s *StatementScope) (*exec.Observation, []plan.Node, func() bool) {
	f := s.autoExp.frame
	if f == nil {
		return nil, nil, func() bool { return s.autoExp.frame == nil }
	}
	var nodes []plan.Node
	for _, r := range f.renderers {
		nodes = append(nodes, r.PresentedNodes()...)
	}
	return f.observation, nodes, func() bool {
		return f.finished && f.renderers == nil && f.observation == nil && f.parameters == "" && f.source == "" && f.context == "" && f.primary == nil
	}
}
func AutoExplainActiveForTest(s *StatementScope) bool       { return s.autoExp.frame != nil }
func AutoExplainPortalActiveForTest(p *protocolPortal) bool { return p.autoExp.frame != nil }

func AutoExplainPortalRetirementForTest(p *protocolPortal) func() bool {
	f := p.autoExp.frame
	return func() bool {
		return f != nil && f.finished && f.observation == nil && f.renderers == nil &&
			f.source == "" && f.parameters == "" && p.autoExp.frame == nil
	}
}
