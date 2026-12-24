package core

import (
	"context"
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/typedef"
	"stuntgres/internal/sqltype"
)

// A binder borrows this capability only from its mutex-owning statement caller.
// The input resolver, type graph and CHECK evaluator are already captured; the
// unlocked phase never resolves a new name or retries a side-effecting CHECK.
func (s *StatementScope) DecodeDomainInputRelock(
	ctx context.Context,
	typ *sqltype.Descriptor,
	text string,
	typmod int32,
	input sqltype.InputEnvironment,
) (sqltype.Value, error) {
	eval, ok := input.DomainChecks.(*exec.Context)
	if !ok || ScopeOf(eval.Host) != s || eval.Catalog.State() == nil {
		return sqltype.Value{}, fmt.Errorf("stuntgres: missing captured domain input authority")
	}
	e := s.Engine()
	providers := typedef.CaptureDomainInputProviders(eval.Catalog, typ)
	e.Mu.Unlock()
	value, err := typ.InputWithEnvironment(ctx, text, typmod, input)
	e.Mu.Lock()
	if err != nil {
		return sqltype.Value{}, err
	}
	if err := ctx.Err(); err != nil {
		return sqltype.Value{}, err
	}
	current, err := e.AuthorizationLocked(s.Op)
	if err != nil {
		return sqltype.Value{}, err
	}
	// Preserve the actual trusted caller captured before input, including a
	// local RI actor; later session capture cannot substitute another principal.
	if routineAuth := RoutineAuthorityView(eval); routineAuth != nil {
		current.State.CurrentUser, current.StatementUser = routineAuth.State.CurrentUser, routineAuth.StatementUser
		if err := current.Roles.ValidatePrincipal(current.State.CurrentUser); err != nil {
			return sqltype.Value{}, err
		}
	}
	e.Mu.Unlock()
	err = s.readmitPreparedPrograms(current)
	e.Mu.Lock()
	if err != nil {
		return sqltype.Value{}, err
	}
	if current.Catalog.CatalogOwner() != eval.Catalog.CatalogOwner() || current.Catalog.Epoch() != eval.Catalog.Epoch() {
		return sqltype.Value{}, ids.ErrCatalogReplaced
	}
	for _, provider := range providers {
		if current.Catalog.Get(provider.Address()) != provider {
			return sqltype.Value{}, catalog.Conflict{}
		}
	}
	return value, nil
}

func (s *StatementScope) PrepareIsnInput(ctx context.Context, target *sqltype.Descriptor) (bool, error) {
	view := s.Domains.InputCatalog
	if view.State() == nil {
		view = s.ResolutionCatalog()
	}
	return exec.PrepareIsnInput(ctx, HostOf(s), view, target)
}

// domainScope is the statement's domain group: the lazily built domain check
// evaluation context, the prepared check programs and the input catalog.
// Every statement execution sets the input catalog, so it is a value group
// rather than a pointer slot.
type domainScope struct {
	evaluation     *exec.Context
	PreparedChecks map[*catalog.Type]exec.DomainCheckProgram
	InputCatalog   catalog.Read
}

// endAdmission drops the prepared checks and the evaluation context borrowed
// from the statement's admission. The input catalog stays.
func (d *domainScope) endAdmission() {
	d.PreparedChecks, d.evaluation = nil, nil
}

type domainRoutineLexical struct {
	evaluation   *exec.Context
	inputCatalog catalog.Read
}

func (d *domainScope) saveRoutineLexical() domainRoutineLexical {
	return domainRoutineLexical{evaluation: d.evaluation, inputCatalog: d.InputCatalog}
}

func (d *domainScope) restoreRoutineLexical(saved domainRoutineLexical) {
	d.evaluation, d.InputCatalog = saved.evaluation, saved.inputCatalog
}
