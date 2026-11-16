package expr

import (
	"context"
	"fmt"

	"stuntgres/internal/sqltype"
)

// Source explicitly grants typed FROM-placement permission in the closed
// function-source lane. Set cardinality is independent; Composite or Renderable
// membership does not grant this permission.
type Source interface {
	Expr
	SourceAllowed() (allowed, returnsSet bool)
}

// SourceResultDeclaration opts a source into its nominal result's backing
// declaration for column nullability. A nominal result alone supplies identity
// and shape, not this metadata claim. The binder resolves and validates the
// declaration; this hook neither reads the catalog nor evaluates the source.
type SourceResultDeclaration interface {
	SourceResultDeclaration() bool
}

type ScalarSourceOut interface{ ScalarSourceOutName() string }
type SourceOccurrence interface{ SameSourceOccurrence(Expr) bool }
type SourceOpening interface {
	OpenSource(Context) (SourceCursor, error)
}

// SourceAdvancing borrows the evaluator anew at each actual value-per-call
// invocation. The pure cursor never retains a session, evaluator or SQL actor.
type SourceAdvancing interface {
	AdvanceSource(context.Context, Context, *SourceCursor) (sqltype.Value, bool, error)
}

// SourceCursor is invocation-private and must not be copied after advancement.
// State, when needed, points to the owner's native cursor or immutable provider
// payload (catalog metadata), never a second adapter. Only that owner interprets
// it. Shared fields support scalar, owned-vector, borrowed-payload and arithmetic
// providers without allocating an interface implementation per open. No analyzed
// node or evaluation context is retained.
type SourceCursor struct {
	// Type is the result descriptor bound at open, retained for typed EOF.
	Type *sqltype.Descriptor
	// Value is a scalar-once value or a borrowed immutable provider payload.
	Value sqltype.Value
	// Values is a collection already completed privately by its provider.
	Values []sqltype.Value
	// Position is the next vector/payload index, or scalar presence index.
	Position int
	// Current, Stop and Step are shared checked arithmetic progression state.
	Current, Stop, Step int64
	// Exhausted prevents further emission; Close also releases all payloads.
	Exhausted bool
	// State is owner-native cursor state or borrowed immutable metadata.
	State   any
	Advance func(context.Context, *SourceCursor) (sqltype.Value, bool, error)
	// Release receives only State so closing an inline cursor does not force
	// the caller-owned handle to escape through an indirect callback.
	Release     func(any)
	initialized bool
}

func NewSourceCursor(s SourceCursor) SourceCursor {
	s.initialized = true
	return s
}

// Initialized distinguishes an unopened cursor before a native call boundary.
func (s *SourceCursor) Initialized() bool { return s.initialized }

func (s *SourceCursor) Next(ctx context.Context) (sqltype.Value, bool, error) {
	if err := ctx.Err(); err != nil {
		s.Close()
		return sqltype.Value{}, false, err
	}
	if !s.initialized {
		return sqltype.Value{}, false, fmt.Errorf("stuntgres: unopened function set cursor")
	}
	if s.Exhausted {
		s.Close()
		return sqltype.Null(s.Type), false, nil
	}
	value, present, err := s.Advance(ctx, s)
	if err != nil {
		s.Close()
		return sqltype.Value{}, false, err
	}
	if !present {
		s.Close()
		return sqltype.Null(s.Type), false, nil
	}
	return value, true, nil
}

func (s *SourceCursor) Close() {
	if s.Release != nil {
		s.Release(s.State)
		s.Release = nil
	}
	s.State = nil
	s.Values = nil
	s.Value = sqltype.Value{}
	s.Exhausted = true
}

func ScalarSource(value sqltype.Value) SourceCursor {
	return NewSourceCursor(SourceCursor{Type: value.Type(), Value: value, Advance: nextScalarSource})
}

// EvaluatedSource turns the result of one Eval into the source of a scalar
// call placed in FROM: a single-row source of value, or err.
func EvaluatedSource(value sqltype.Value, err error) (SourceCursor, error) {
	if err != nil {
		return SourceCursor{}, err
	}
	return ScalarSource(value), nil
}

func nextScalarSource(_ context.Context, s *SourceCursor) (sqltype.Value, bool, error) {
	if s.Position != 0 {
		return sqltype.Value{}, false, nil
	}
	s.Position++
	return s.Value, true, nil
}

func OwnedSource(typ *sqltype.Descriptor, values []sqltype.Value) SourceCursor {
	return NewSourceCursor(SourceCursor{Type: typ, Values: values, Advance: nextOwnedSource})
}

func nextOwnedSource(_ context.Context, s *SourceCursor) (sqltype.Value, bool, error) {
	if s.Position == len(s.Values) {
		return sqltype.Value{}, false, nil
	}
	value := s.Values[s.Position]
	s.Position++
	return value, true, nil
}

// SourceTraits queries only explicit typed FROM-placement permission and set
// cardinality, never scalar evaluation.
func SourceTraits(e Expr) (bool, bool) {
	if source, ok := e.(Source); ok {
		return source.SourceAllowed()
	}
	return false, false
}

func IsSetSource(e Expr) bool {
	_, set := SourceTraits(e)
	return set
}

func AllowsSource(e Expr) bool {
	admitted, _ := SourceTraits(e)
	return admitted
}

func SourceOutName(e Expr) string {
	if out, ok := e.(ScalarSourceOut); ok {
		return out.ScalarSourceOutName()
	}
	return ""
}
