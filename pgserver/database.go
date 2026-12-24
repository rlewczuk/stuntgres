package pgserver

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"stuntgres/internal/serverauth"
	"stuntgres/internal/serverref"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/settings"
	"stuntgres/internal/parser"
	"stuntgres/internal/pgsession"
)

// Each managed database owns an independent catalog and role set.
// Network identities are allocated by the physical server, bootstrap uses 1.
type database struct {
	engine    *core.Engine
	settings  map[string]struct{} // Immutable definition names, never effective values.
	reference *serverref.Config   // Immutable; non-nil runs every connection in dual-backend mode.
}

type startupDefaults map[string]string

func newDatabases(ctx context.Context, users serverauth.Accounts, restored []string) (map[string]*database, error) {
	names := make(map[string]bool) // Value marks a selected restore file.
	for _, a := range users {
		for _, name := range a.Databases {
			names[name] = false
		}
	}
	for _, name := range restored {
		if err := serverauth.ValidName(name, true); err != nil {
			return nil, err
		}
		names[name] = true
	}
	ordered := make([]string, 0, len(names))
	for name := range names {
		ordered = append(ordered, name)
	}
	sort.Strings(ordered)
	databases := make(map[string]*database, len(ordered))
	for _, name := range ordered {
		d := &database{engine: engine.NewWithSettings(nil, name, false), settings: make(map[string]struct{})}
		if err := d.provision(ctx, name, users, names[name]); err != nil {
			return nil, fmt.Errorf("database %q: %w", name, err)
		}
		databases[name] = d
	}
	return databases, nil
}
func allowed(a serverauth.Account, name string) bool {
	for _, db := range a.Databases {
		if db == name {
			return true
		}
	}
	return false
}
func (d *database) provision(ctx context.Context, name string, users serverauth.Accounts, restoring bool) error {
	postgres, err := d.engine.ResolveLogin("postgres")
	if err != nil {
		return err
	}
	return withBootstrapSession(ctx, d.engine, postgres, pgsession.SettingNames(d.settings), func(boot *session.Session) error {
		ordered := make([]string, 0, len(users))
		for username, a := range users {
			// Dumps retain owners but exclude principals; restore provisions every
			// known principal while network admission still checks the account grant.
			if restoring || allowed(a, name) {
				ordered = append(ordered, username)
			}
		}
		sort.Strings(ordered)
		for _, username := range ordered {
			if username == "postgres" {
				continue
			}
			if _, exists := d.engine.Roles().Lookup(username); exists {
				return fmt.Errorf("account %q collides with a predefined role", username)
			}
			if err := bootstrapExecute(ctx, d.engine, boot, "CREATE ROLE "+quoteIdentifier(username)+" LOGIN SUPERUSER"); err != nil {
				return err
			}
		}
		return nil
	})
}

func createBootstrapDatabase(ctx context.Context, e *core.Engine, name string) error {
	roles := e.Roles()
	owner, err := roles.Descriptor(roles.BootstrapRef())
	if err != nil {
		return err
	}
	return withBootstrapSession(ctx, e, owner.Ref, settings.WritableMaintenanceDefaults{}, func(boot *session.Session) error {
		return bootstrapExecute(ctx, e, boot, "CREATE DATABASE "+quoteIdentifier(name)+" OWNER "+quoteIdentifier(owner.Name))
	})
}

func withBootstrapSession(ctx context.Context, e *core.Engine, principal authorization.PrincipalRef, defaults settings.SessionDefaultProvider, run func(*session.Session) error) (err error) {
	admission, err := e.AdmitDatabase(ctx, principal, 1, core.DatabaseSelector{})
	if err != nil {
		return err
	}
	defer admission.Release()
	boot, err := admission.Target().StartSession(ctx, admission, session.SessionStart{ID: 1, Defaults: defaults})
	if err != nil {
		return err
	}
	defer func() {
		boot.RequestEnd(session.CleanClose)
		err = errors.Join(err, boot.WaitEnd(context.Background()))
	}()
	return run(boot)
}
func quoteIdentifier(name string) string { return `"` + strings.ReplaceAll(name, `"`, `""`) + `"` }
func bootstrapExecute(ctx context.Context, e *core.Engine, sess *session.Session, source string) (err error) {
	op, options, err := sess.AcquireCommand(ctx)
	if err != nil {
		return err
	}
	defer op.Done()
	scope, err := e.StartStatement(op)
	if err != nil {
		return op.CommandError(err)
	}
	defer func() { err = op.CommandError(err) }()
	defer scope.FinishDeferred(&err)
	statements, err := parser.ParseWithOptions(source, options)
	if err != nil {
		return err
	}
	if len(statements) != 1 {
		return errors.New("bootstrap requires one statement")
	}
	result, err := scope.Execute(statements[0], 0, nil)
	if result.Rows != nil {
		err = errors.Join(err, result.Rows.Close())
	}
	return err
}

// attachReferences enables dual-backend mode for each configured database.
func attachReferences(databases map[string]*database, references map[string]serverref.Config) error {
	for name, c := range references {
		d, ok := databases[name]
		if !ok {
			return fmt.Errorf("reference for unknown database %q", name)
		}
		d.reference = &c
	}
	return nil
}
func databaseNames(databases map[string]*database) []string {
	names := make([]string, 0, len(databases))
	for name := range databases {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
