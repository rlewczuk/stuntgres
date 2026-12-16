package exec

import (
	"context"
	"fmt"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

// PgBuffercacheRuntime is the live statement host's pg_buffercache service;
// core's statementHost implements it.
type PgBuffercacheRuntime interface {
	PgBuffercache(result *sqltype.Descriptor, occupiedOnly bool) (expr.SourceCursor, error)
	PgBuffercacheNUMA(result *sqltype.Descriptor) (expr.SourceCursor, error)
	PgBuffercacheEviction(n plan.InstalledPgBuffercacheEvictionExpr, input int64) ([3]int64, error)
	PgBuffercacheAggregate(n plan.InstalledPgBuffercacheAggregateExpr) (functions.PgBuffercacheCounts, error)
}

var pgBuffercachePageTypes = [...]sqltype.ID{sqltype.Int4, sqltype.Oid, sqltype.Oid, sqltype.Oid, sqltype.Int2, sqltype.Int8, sqltype.Bool, sqltype.Int2, sqltype.Int4}
var pgBuffercacheNUMATypes = [...]sqltype.ID{sqltype.Int4, sqltype.Int8, sqltype.Int4}

func (r installedRuntime) OpenPgBuffercache(n plan.InstalledPgBuffercacheExpr) (expr.SourceCursor, error) {
	c := r.c
	if err := EvaluationContext(c); err != nil {
		return expr.SourceCursor{}, err
	}
	view := preparation.DomainCatalog(c)
	if n.Procedure == nil ||
		n.RoutineReference != n.Procedure ||
		n.Ref.Address != n.Procedure.Address() ||
		!preparation.StoredReferenceValid(view, c.RoutineConsumer, n.Ref) {
		return expr.SourceCursor{}, fmt.Errorf("stuntgres: invalid installed pg_buffercache reference")
	}
	current, err := routine.ValidateStoredRoutineDescriptor(view, n.Procedure)
	if err != nil {
		return expr.SourceCursor{}, err
	}
	if err := extension.ValidatePgBuffercacheIdentity(view, current, n.Ref); err != nil {
		return expr.SourceCursor{}, err
	}
	call := n.PgBuffercache
	call.RoutineReference = current
	if err := extension.ValidatePgBuffercacheCall(view, current, call); err != nil {
		return expr.SourceCursor{}, err
	}
	// The released source is value-per-call: first setup and the first tuple
	// share one actual invocation. No owner or snapshot is retained before demand.
	return expr.NewSourceCursor(expr.SourceCursor{Type: n.Usage.Type, Position: -1, Advance: unopenedPgBuffercache}), nil
}

func unopenedPgBuffercache(context.Context, *expr.SourceCursor) (sqltype.Value, bool, error) {
	return sqltype.Value{}, false, fmt.Errorf("stuntgres: missing pg_buffercache first-call authority")
}

func (r installedRuntime) AdvancePgBuffercache(n plan.InstalledPgBuffercacheExpr, ctx context.Context, cursor *expr.SourceCursor) (sqltype.Value, bool, error) {
	c := r.c
	if ctx.Err() != nil || !cursor.Initialized() || cursor.Exhausted {
		return cursor.Next(ctx)
	}
	body, err := n.Info.EnterRoutine(c, nil)
	if err != nil {
		cursor.Close()
		return sqltype.Value{}, false, err
	}
	defer body.Leave()
	if cursor.Position < 0 {
		first, err := r.pgBuffercacheRows(n)
		if err != nil {
			cursor.Close()
			return sqltype.Value{}, false, err
		}
		*cursor = first
	}
	return cursor.Next(ctx)
}

func (r installedRuntime) pgBuffercacheRows(n plan.InstalledPgBuffercacheExpr) (expr.SourceCursor, error) {
	c := r.c
	view := preparation.DomainCatalog(c)
	current, err := routine.ValidateStoredRoutineDescriptor(view, n.Procedure)
	if err != nil {
		return expr.SourceCursor{}, err
	}
	if err := extension.ValidatePgBuffercacheIdentity(view, current, n.Ref); err != nil {
		return expr.SourceCursor{}, err
	}
	auth, current, err := admitInstalledRoutine(c, n.Procedure)
	if err != nil {
		return expr.SourceCursor{}, err
	}
	n.Ref.Epoch = auth.Catalog.Epoch()
	if err := extension.ValidatePgBuffercacheIdentity(auth.Catalog, current, n.Ref); err != nil {
		return expr.SourceCursor{}, err
	}
	call := n.PgBuffercache
	call.RoutineReference = current
	if err := extension.ValidatePgBuffercacheCall(auth.Catalog, current, call); err != nil {
		return expr.SourceCursor{}, err
	}
	// Invoker authorization deliberately precedes the released execution-time
	// anonymous record/count/type checks, including permission on bad shapes.
	shape := n.Usage.Type
	if shape == nil || !shape.IsComposite() {
		return expr.SourceCursor{}, sqlstate.New("XX000", "return type must be a row type")
	}
	types := pgBuffercachePageTypes[:]
	if n.Kind == functions.PgBuffercacheNUMA {
		types = pgBuffercacheNUMATypes[:]
	}
	if shape.CompositeLen() != len(types) && !(n.Kind == functions.PgBuffercachePages && shape.CompositeLen() == 8) {
		return expr.SourceCursor{}, sqlstate.New("XX000", "incorrect number of output arguments")
	}
	for i := range shape.CompositeLen() {
		actual, ok := auth.Catalog.LookupType(types[i])
		if !ok {
			return expr.SourceCursor{}, fmt.Errorf("stuntgres: missing pg_buffercache field type")
		}
		expected := shape.CompositeMember(i).Usage.Type
		if expected != actual {
			return expr.SourceCursor{}, &sqlstate.Error{
				Severity:            "ERROR",
				SeverityUnlocalized: "ERROR",
				Code:                "42804",
				Message:             "function return row and query-specified return row do not match",
				Detail:              fmt.Sprintf("Returned type %s at ordinal position %d, but query expects %s.", actual.DiagnosticName(), i+1, expected.DiagnosticName()),
			}
		}
	}
	host, ok := c.LiveHost().(PgBuffercacheRuntime)
	if !ok {
		return expr.SourceCursor{}, fmt.Errorf("stuntgres: pg_buffercache lacks statement scope")
	}
	if n.Kind == functions.PgBuffercacheNUMA {
		return host.PgBuffercacheNUMA(shape)
	}
	return host.PgBuffercache(shape, c.pgBuffercacheOccupied)
}
