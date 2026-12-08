package routine

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/proc"
	"stuntgres/internal/sqltype"
)

// ValidateBuiltinDeclarationBody authenticates the private canonical recipe,
// independently of mutable cost/ACL metadata and executable callee providers.
func ValidateBuiltinDeclarationBody(d *catalog.Procedure) error {
	if d == nil || d.Builtin == nil || builtinRoutineByOID[d.Address().ObjectID] != d.Builtin || !proc.IsRoutineDeclarationCapture(d.DeclarationBody, builtinRoutineDeclarationBodies[d.Address().ObjectID]) {
		return fmt.Errorf("stuntgres: foreign builtin declaration body")
	}
	return nil
}

// CaptureBuiltinDeclarationBodies attaches the released payload of each builtin
// declaration to its unpublished seed owner. A payload is built when it is first
// read, from the immutable catalog that seed returns by then: its types,
// operators and routines are the builtin ones. Nothing binds SQL.
func CaptureBuiltinDeclarationBodies(read catalog.Read, seed func() catalog.Read) error {
	for id, canonical := range builtinRoutineDeclarationBodies {
		owner, ok := read.Procedure(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: id})
		if !ok || owner.DeclarationBody != canonical || owner.Builtin != builtinRoutineByOID[id] {
			return fmt.Errorf("stuntgres: foreign builtin declaration %d", id)
		}
		body, err := proc.DeferRoutineDeclaration(canonical, func() (*sqltype.NodeTreePayload, error) {
			read := seed()
			c := builtinDeclarationCapture{DeclarationAnalysis: proc.DeclarationAnalysis{Types: read.LookupType}, ctx: context.Background(), read: read}
			payload := c.body(uint32(id), owner.Signature, uint32(owner.Result))
			if err := c.err(); err != nil {
				return nil, fmt.Errorf("stuntgres: declaration %d: %w", id, err)
			}
			return payload, nil
		})
		if err != nil {
			return err
		}
		// Executable builtin bodies refer to this descriptor, which is not
		// published yet.
		owner.DeclarationBody = body
	}
	return nil
}

type builtinDeclarationCapture struct {
	proc.DeclarationAnalysis
	ctx     context.Context
	read    catalog.Read
	failure error
}

func (c *builtinDeclarationCapture) err() error {
	if c.failure != nil {
		return c.failure
	}
	return c.Err()
}
func (c *builtinDeclarationCapture) literal(id sqltype.ID, text string) *sqltype.NodeTreePayload {
	d, ok := c.read.LookupType(id)
	if !ok {
		c.failure = fmt.Errorf("missing declaration type %d", id)
		return nil
	}
	return c.Const(c.ctx, d, text, false)
}
func (c *builtinDeclarationCapture) alias(id sqltype.ID, object uint32) *sqltype.NodeTreePayload {
	d, ok := c.read.LookupType(id)
	if !ok {
		c.failure = fmt.Errorf("missing declaration alias %d", id)
		return nil
	}
	var value sqltype.Value
	var err error
	if id == sqltype.Regclass {
		value = sqltype.String(d, strconv.FormatUint(uint64(object), 10))
	} else {
		value, err = sqltype.RegObjectValue(d, object)
	}
	if err != nil {
		c.failure = err
		return nil
	}
	return c.Datum(c.ctx, d.Usage(), value)
}
func (c *builtinDeclarationCapture) op(symbol string, left, right, result uint32, args ...*sqltype.NodeTreePayload) *sqltype.NodeTreePayload {
	for _, row := range builtinOperators {
		if row.name != symbol || uint32(row.left) != left || uint32(row.right) != right {
			continue
		}
		d, ok := c.read.Operator(ids.ObjectAddress{ClassID: ids.OperatorClassID, ObjectID: row.oid})
		if !ok || d.Function == 0 || uint32(d.Result) != result {
			c.failure = fmt.Errorf("missing declaration operator %s(%d,%d)", symbol, left, right)
			return nil
		}
		return c.Operator(uint32(d.Address().ObjectID), uint32(d.Function), result, 0, 0, args...)
	}
	c.failure = fmt.Errorf("unknown declaration operator %s(%d,%d)", symbol, left, right)
	return nil
}
func (c *builtinDeclarationCapture) call(id, result, input uint32, format int, args ...*sqltype.NodeTreePayload) *sqltype.NodeTreePayload {
	// Fixed release identities remain metadata slots, not provider lookups.
	// Some genuine release callees deliberately have no executable native row.
	coll := uint32(0)
	if result == 25 || result == 1009 {
		coll = 100
	}
	return c.Function(id, result, coll, input, format, false, args...)
}
func (c *builtinDeclarationCapture) body(id uint32, signature catalog.ProcedureSignature, resultType uint32) *sqltype.NodeTreePayload {
	if id == 6183 || id == 6184 {
		return c.debug(id == 6183)
	}
	if id == 1215 || id == 1216 || id == 1348 || id == 1993 {
		return c.description(id)
	}
	var formals []uint32
	if signature != "" {
		for word := range strings.SplitSeq(string(signature), ",") {
			n, err := strconv.ParseUint(word, 10, 32)
			if err != nil {
				c.failure = err
				return nil
			}
			formals = append(formals, uint32(n))
		}
	}
	p := func(n int) *sqltype.NodeTreePayload {
		if n < 1 || n > len(formals) {
			c.failure = fmt.Errorf("invalid declaration formal")
			return nil
		}
		typ, coll := formals[n-1], uint32(0)
		if d, ok := c.read.LookupType(sqltype.ID(typ)); ok {
			coll = d.Usage().Collation.ID
		}
		return c.Param(n, typ, coll)
	}
	integer := func(n int) *sqltype.NodeTreePayload { return c.literal(sqltype.Int4, strconv.Itoa(n)) }
	f := c.call
	var leaf *sqltype.NodeTreePayload
	switch id {
	case 879, 880:
		callee := uint32(873)
		if id == 880 {
			callee = 874
		}
		leaf = f(callee, 25, 100, 0, p(1), p(2), c.literal(sqltype.Text, " "))
	case 2325:
		leaf = f(2332, 20, 100, 0, p(1), c.literal(sqltype.Text, "main"))
	case 5023, 1296, 1298, 1848, 2546, 2547, 2548, 2549, 2550, 2631:
		leaf = c.op("+", formals[1], formals[0], resultType, p(2), p(1))
	case 1305, 1306, 1307, 1309, 1310, 1311, 2042, 2043, 2044:
		base := formals[0]
		end1, end2 := p(2), p(4)
		if formals[1] == 1186 {
			end1 = c.op("+", base, 1186, base, p(1), p(2))
		}
		if formals[3] == 1186 {
			end2 = c.op("+", base, 1186, base, p(3), p(4))
		}
		callee := uint32(1304)
		if base == 1083 {
			callee = 1308
		}
		if base == 1114 {
			callee = 2041
		}
		leaf = f(callee, 16, 0, 3, p(1), end1, p(3), end2)
	case 1384:
		leaf = f(2021, 701, 100, 0, p(1), f(2024, 1114, 0, 1, p(2)))
	case 1386:
		current := c.Node(sqltype.NodeTreeSQLValueFunction, sqltype.NodeTreeInt(0), c.TypeField(1082), sqltype.NodeTreeInt(-1), sqltype.NodeTreeLocation())
		leaf = f(1199, 1186, 0, 0, f(1174, 1184, 0, 1, current), p(1))
	case 1426:
		leaf = f(137, 16, 0, 0, p(2), p(1))
	case 1481, 1741:
		leaf = f(1736, 1700, 0, 0, f(1740, 1700, 0, 2, integer(10)), p(1))
	case 1544:
		leaf = f(1475, 604, 0, 0, integer(12), p(1))
	case 1708:
		leaf = f(1707, 1700, 0, 0, p(1), integer(0))
	case 1710:
		leaf = f(1709, 1700, 0, 0, p(1), integer(0))
	case 1810, 1811:
		callee, input := uint32(720), uint32(0)
		if id == 1811 {
			callee, input = 1374, 100
		}
		leaf = c.op("*", 23, 23, 23, f(callee, 23, input, 0, p(1)), integer(8))
	case 1812:
		leaf = f(1681, 23, 0, 0, p(1))
	case 2059:
		current := c.Node(sqltype.NodeTreeSQLValueFunction, sqltype.NodeTreeInt(0), c.TypeField(1082), sqltype.NodeTreeInt(-1), sqltype.NodeTreeLocation())
		leaf = f(2058, 1186, 0, 0, f(2024, 1114, 0, 1, current), p(1))
	case 3935, 3936:
		clock := f(2649, 1184, 0, 0)
		first := p(1)
		if id == 3935 {
			first = c.op("+", 1184, 1186, 1184, clock, first)
		}
		epoch := c.literal(sqltype.Text, "epoch")
		difference := c.op("-", 1700, 1700, 1700, f(6203, 1700, 100, 3, epoch, first), f(6203, 1700, 100, 3, epoch, clock))
		leaf = f(2626, 2278, 0, 0, f(1746, 701, 0, 2, difference))
	case 2932, 3050:
		// The omitted namespace argument is a genuine empty text[] Const.
		callee, result := uint32(2931), uint32(143)
		if id == 3050 {
			callee, result = 3049, 16
		}
		leaf = f(callee, result, 100, 0, p(1), p(2), c.literal(1009, "{}"))
	case 2074:
		leaf = f(2073, 25, 100, 0, p(1), f(1986, 25, 100, 0, p(2), p(3)))
	default:
		c.failure = fmt.Errorf("unknown declaration owner %d", id)
		return nil
	}
	return c.Return(leaf, false)
}
