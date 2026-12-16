// Package restore owns native Restore replay: the restore run and host, the
// ordered hook table, and Replay over an isolated private stage.
package restore

import (
	"context"
	"fmt"
	"io"

	"stuntgres/internal/engine/control"
	"stuntgres/internal/engine/core"
)

type Origin uint8

const (
	TrustedEngine Origin = iota + 1
	DetachedPublic
	TrustedCluster
)

func (origin Origin) Validate(e *core.Engine, authority *core.ControlSepgsqlAuthority) error {
	switch origin {
	case TrustedEngine, TrustedCluster:
		if authority == nil {
			return nil
		}
	case DetachedPublic:
		return e.ValidateControlSepgsql(authority)
	}
	return fmt.Errorf("stuntgres: invalid native control trust origin")
}

// Replay runs one native Restore over the private stage and publishes the
// result into target.
func Replay(ctx context.Context, target, stage *core.Engine, src io.Reader, origin Origin, authority *core.ControlSepgsqlAuthority) error {
	run := &restoreRun{
		stage:             stage,
		tablespaceRepairs: stage.RestoreTablespaceRepairs(),
		prerequisites:     restorePrerequisites{hostContext: ctx},
		controlOrigin:     origin,
		sepgsql:           restoreSepgsql{authority: authority},
	}
	return control.Restore(ctx, &restoreHost{target: target, run: run}, restoreHooks(run), src)
}
