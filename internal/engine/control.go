package engine

import (
	"context"
	"fmt"
	"io"

	"stuntgres/internal/engine/control"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/restore"
)

// Reset is the trusted host-internal bootstrap replacement contract.
func Reset(ctx context.Context, e *core.Engine) error {
	return resetCatalogContents(ctx, e, restore.TrustedEngine, nil)
}

// ResetWithAuthority is the authenticated public adapter's replacement contract.
// Active simulation requires an actual destination-session admission capture.
func ResetWithAuthority(ctx context.Context, e *core.Engine, authority *core.ControlSepgsqlAuthority) error {
	return resetCatalogContents(ctx, e, restore.DetachedPublic, authority)
}
func resetCatalogContents(ctx context.Context, e *core.Engine, origin restore.Origin, authority *core.ControlSepgsqlAuthority) error {
	if err := origin.Validate(e, authority); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	e.Mu.Lock()
	if err := e.CheckDatabaseLiveLocked(); err != nil {
		e.Mu.Unlock()
		return err
	}
	database := e.DatabaseName
	e.Mu.Unlock()
	fresh := NewWithSettings(nil, database, false)
	if err := fresh.InstallStageProviders(e, core.StageProvidersReplacement); err != nil {
		return err
	}
	fresh.InitializeSepgsqlSeedLabels()
	fresh.TextSearchFiles = e.TextSearchFiles
	fresh.IdentFile = e.IdentFile
	fresh.HBARules = e.HBARules
	if origin == restore.DetachedPublic {
		_, err := e.ReplaceCatalogWithControl(ctx, fresh, fresh.CatalogRead(), nil, authority)
		return err
	}
	_, err := e.ReplaceCatalog(ctx, fresh, fresh.CatalogRead())
	return err
}

// Dump emits replayable logical definitions and rows, including renamed,
// manual, partial and nested partitioned key/index trees. Virtual indexes have
// no physical roots; their actual ancestry and incomplete validity are retained.
//
// Dump reads engine state only in captureDumpLocked, under Engine.mu, through
// the Collect tables (dumpCollectors). It then hands the capture to
// control.Dump, which orders the captured graph and writes the script.
func Dump(ctx context.Context, e *core.Engine, dst io.Writer) error {
	if dst == nil {
		return fmt.Errorf("stuntgres: nil dump writer")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	e.Mu.Lock()
	if err := e.CheckDatabaseLiveLocked(); err != nil {
		e.Mu.Unlock()
		return err
	}
	capture, err := captureDumpLocked(e, ctx)
	e.Mu.Unlock()
	if err != nil {
		return err
	}
	return control.Dump(ctx, capture, dst)
}

// Restore replaces the persistent logical catalog atomically from Dump SQL.
// Partitioned key/index references are reminted against retained live TEMP
// objects; failed or canceled replacement leaves the old tree usable.
// Native replacement is not a PostgreSQL control API.
func Restore(ctx context.Context, e *core.Engine, src io.Reader) error {
	return restoreCatalogContents(ctx, e, src, restore.TrustedEngine, nil)
}

// RestoreWithAuthority replays using an explicit detached destination identity,
// never the source replay session or an implicitly trusted nil capture.
func RestoreWithAuthority(ctx context.Context, e *core.Engine, src io.Reader, authority *core.ControlSepgsqlAuthority) error {
	return restoreCatalogContents(ctx, e, src, restore.DetachedPublic, authority)
}
func restoreCatalogContents(ctx context.Context, e *core.Engine, src io.Reader, origin restore.Origin, authority *core.ControlSepgsqlAuthority) error {
	if err := origin.Validate(e, authority); err != nil {
		return err
	}
	if src == nil {
		return fmt.Errorf("stuntgres: nil restore reader")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	stage, err := e.RestoreStage()
	if err != nil {
		return err
	}
	return restore.Replay(ctx, e, stage, src, origin, authority)
}
