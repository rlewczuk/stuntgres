package sqltype

import (
	"context"
	"fmt"
)

const (
	GinIntarrayOverlap   = 3
	GinIntarrayEqual     = 6
	GinIntarrayContains  = 7
	GinIntarrayContained = 8
	GinIntarrayMatch     = 20
)

// GinIntarrayQueryType is the catalog-selected strategy-20 right formal, not
// part of the declared class identity or the stored value-token type.
func (c IndexClass) GinIntarrayQueryType() *Descriptor { return c.ginIntarrayQuery }

func (c IndexClass) WithGinIntarrayQueryType(query *Descriptor) IndexClass {
	c.ginIntarrayQuery = query
	return c
}

func validIntarrayGINSupports(class IndexClass) bool {
	first := class.Support(1)
	if first.Authority == nil || first.Routine != 351 || class.Support(2).Routine != 2743 {
		return false
	}
	for i := 1; i <= 4; i++ {
		s := class.Support(i)
		provider := BuiltinIndexSupport
		if i >= 3 {
			provider = IntarrayGINIndexSupport
		}
		if s.Provider != provider || s.Authority != first.Authority || s.Class != class.OID() || s.Family != class.FamilyOID() ||
			s.Left != 1007 || s.Right != s.Left || s.Member == 0 || s.Routine == 0 ||
			s.Revision == 0 || s.ClassRevision == 0 || s.FamilyRevision == 0 || s.RoutineRevision == 0 {
			return false
		}
	}
	return true
}

// GinIntarrayQuery is the immutable result of slot 3. It borrows the parsed
// query but neither borrows execution scope nor retains array or posting data.
type GinIntarrayQuery struct {
	keys         []int32
	program      *queryIntPayload
	nodeRoles    []int
	element      *Descriptor
	consistent   IndexSupport
	strategy     int
	searchAll    bool
	noCandidates bool
}

func (q GinIntarrayQuery) KeyCount() int      { return len(q.keys) }
func (q GinIntarrayQuery) SearchAll() bool    { return q.searchAll }
func (q GinIntarrayQuery) NoCandidates() bool { return q.noCandidates }

func (q GinIntarrayQuery) Key(i int) GinToken {
	return GinToken{Element: Value{typ: q.element, integer: int64(q.keys[i])}}
}

func (p GinBinding) PrepareIntarrayQuery(ctx context.Context, strategy int, v Value, input InputEnvironment) (GinIntarrayQuery, error) {
	if err := ctx.Err(); err != nil {
		return GinIntarrayQuery{}, err
	}
	if !p.intarray {
		return GinIntarrayQuery{}, fmt.Errorf("foreign GIN intarray probe")
	}
	formal := p.Usage.Type.BaseType()
	switch strategy {
	case GinIntarrayOverlap, GinIntarrayEqual, GinIntarrayContains, GinIntarrayContained:
	case GinIntarrayMatch:
		formal = p.Class.GinIntarrayQueryType()
		if !formal.IsQueryInt() {
			return GinIntarrayQuery{}, fmt.Errorf("missing GIN intarray query formal")
		}
	default:
		return GinIntarrayQuery{}, fmt.Errorf("invalid GIN intarray strategy")
	}
	if formal == nil || v.typ != formal {
		return GinIntarrayQuery{}, fmt.Errorf("foreign GIN intarray query generation")
	}
	if v.null {
		return GinIntarrayQuery{noCandidates: true}, nil
	}
	body, err := enterIndexSupport(input, p.Class.Support(3), 3)
	if err != nil {
		return GinIntarrayQuery{}, err
	}
	defer body.Leave()
	q := GinIntarrayQuery{element: p.element, consistent: p.Class.Support(4), strategy: strategy}
	if strategy != GinIntarrayMatch {
		if err := validateIntarray(ctx, v); err != nil {
			return GinIntarrayQuery{}, err
		}
		elements := v.arrayPayload().elements
		if len(elements) != 0 {
			q.keys = make([]int32, 0, min(16, len(elements)))
			seen := make(map[int32]struct{})
			for _, item := range elements {
				if err := ctx.Err(); err != nil {
					return GinIntarrayQuery{}, err
				}
				key := int32(item.integer)
				if _, present := seen[key]; !present {
					seen[key] = struct{}{}
					q.keys = append(q.keys, key)
				}
			}
		}
		return q, ctx.Err()
	}
	if v.queryIntPayload() != nil && len(v.queryIntPayload().nodes) == 0 {
		q.noCandidates = true
		return q, ctx.Err()
	}
	if !v.validQueryInt() {
		return GinIntarrayQuery{}, fmt.Errorf("invalid intarray query payload")
	}
	q.program = v.queryIntPayload()
	if err := q.extractProgramKeys(ctx); err != nil {
		return GinIntarrayQuery{}, err
	}
	return q, nil
}

func (q *GinIntarrayQuery) extractProgramKeys(ctx context.Context) error {
	// The parser emits children before parents. Nonnegative roles are literal
	// key ordinals; negative roles record requiredness for interior nodes.
	const required, optional = -1, -2
	nodes := q.program.nodes
	q.nodeRoles = make([]int, len(nodes))
	q.keys = make([]int32, 0, min(16, len(nodes)))
	ordinals := make(map[int32]int)
	for i, node := range nodes {
		if i&255 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		if !node.valid(i) {
			return fmt.Errorf("invalid intarray query payload")
		}
		role := optional
		switch node.op {
		case 'v':
			var found bool
			if role, found = ordinals[node.value]; !found {
				role = len(q.keys)
				ordinals[node.value] = role
				q.keys = append(q.keys, node.value)
			}
		case '&':
			if q.nodeRoles[node.left] >= required || q.nodeRoles[node.right] >= required {
				role = required
			}
		case '|':
			if q.nodeRoles[node.left] >= required && q.nodeRoles[node.right] >= required {
				role = required
			}
		}
		q.nodeRoles[i] = role
	}
	q.searchAll = q.nodeRoles[q.program.root] == optional
	return ctx.Err()
}

// Consistent enters slot 4 only when there are candidates. Array search
// modes have already selected their consistent candidates; only the Boolean
// mode needs per-candidate membership evaluation, and it is exact.
func (q GinIntarrayQuery) Consistent(ctx context.Context, input InputEnvironment, candidates int, posted func(int, int) (bool, error), keep func(int)) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	recheck := q.strategy == GinIntarrayEqual || q.strategy == GinIntarrayContained
	if candidates == 0 {
		return recheck, nil
	}
	body, err := enterIndexSupport(input, q.consistent, 4)
	if err != nil {
		return false, err
	}
	defer body.Leave()
	if q.program == nil {
		return recheck, ctx.Err()
	}
	var inline [32]int
	scratch := inline[:0]
	for row := range candidates {
		var matched bool
		scratch, matched, err = walkIntarrayQuery(ctx, q.program, scratch, func(node int, _ int32) (bool, error) {
			return posted(row, q.nodeRoles[node])
		})
		if err != nil {
			return false, err
		}
		if matched {
			keep(row)
		}
	}
	return false, ctx.Err()
}
