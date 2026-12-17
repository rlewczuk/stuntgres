package sqltype

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"stuntgres/internal/sqlstate"
)

func (d *Descriptor) Input(ctx context.Context, text string, typmod int32) (Value, error) {
	return d.InputWithEnvironment(ctx, text, typmod, InputEnvironment{})
}

func (d *Descriptor) InputWithEnvironment(ctx context.Context, text string, typmod int32, env InputEnvironment) (Value, error) {
	return d.inputWithPurpose(ctx, text, typmod, env, implicitTypeIO)
}

// InputEnteredTypeIO executes the same kernel for an authenticated explicit
// input routine whose actual body has already been entered by its SQL owner.
// Only this exact installed scalar leaf is suppressed, never child codecs.
func (d *Descriptor) InputEnteredTypeIO(ctx context.Context, text string, typmod int32, env InputEnvironment) (Value, error) {
	if !d.IsInstalledScalar() {
		return Value{}, fmt.Errorf("stuntgres: entered type input requires an exact installed scalar leaf")
	}
	return d.inputWithPurpose(ctx, text, typmod, env, enteredTypeIOLeaf)
}

func (d *Descriptor) inputWithPurpose(ctx context.Context, text string, typmod int32, env InputEnvironment, purpose typeIOPurpose) (Value, error) {
	if err := ctx.Err(); err != nil {
		return Value{}, err
	}
	if d.IsDomain() {
		if typmod != -1 {
			return Value{}, fmt.Errorf("invalid domain input modifier")
		}
		base := d.Usage().BaseUsage()
		value, err := base.Type.InputWithEnvironment(ctx, text, base.Typmod, env)
		if err != nil {
			return Value{}, err
		}
		if err := d.CheckDomainInput(ctx, value, env); err != nil {
			return Value{}, err
		}
		return d.Wrap(value)
	}
	// Dummy pseudo input routines report their SQL diagnostic without granting
	// the lookup-only identity ordinary datum or codec authority.
	if IsPseudo(d.id) && d.id != Void && d.id != Unknown && d.id != CString && d.id != Record {
		return Value{}, sqlstate.New("0A000", "cannot accept a value of type "+d.DiagnosticName())
	}
	if !d.Concrete() || !d.validTypmod(typmod) {
		return Value{}, fmt.Errorf("invalid input usage")
	}
	if env.ExactSnapshot && typmod >= 0 {
		value, err := d.inputWithPurpose(ctx, text, -1, env, purpose)
		if err != nil {
			return Value{}, err
		}
		target := d.Usage()
		target.Typmod = typmod
		plan, err := PlanCoercion(d.Usage(), target, Assignment)
		if err != nil {
			return Value{}, err
		}
		return plan.Apply(ctx, value, env, OutputEnvironment{})
	}
	if purpose != enteredTypeIOLeaf && env.TypeIO != nil && d.IsInstalledScalar() {
		body, err := env.TypeIO.EnterTypeIO(ctx, d, TypeIOInput)
		if err != nil {
			return Value{}, err
		}
		defer body.Leave()
	}
	if c := d.installedCodec(); c != nil && c.noIO {
		return c.input(d, ctx, text, typmod, env)
	}
	if d.IsCatalogVector() {
		if err := ValidateTextInput(text); err != nil {
			return Value{}, err
		}
		return d.catalogVectorInput(ctx, text)
	}
	if d.IsArray() {
		if err := ValidateTextInput(text); err != nil {
			return Value{}, err
		}
		return d.arrayInput(ctx, text, typmod, env)
	}
	if d.IsDeferredRecord() {
		return Value{}, sqlstate.New("0A000", "input of anonymous composite types is not implemented")
	}
	if d.IsComposite() {
		if err := validateCompositeInput(ctx, text); err != nil {
			return Value{}, err
		}
		// A negative typmod carries no anonymous record declaration. JSON's
		// fixed RECORD formal may transport NULL on an occurrence-owned shape,
		// but record_in cannot decode text without a named/registered layout.
		if d.id == Record && typmod < 0 {
			return Value{}, sqlstate.New("0A000", "input of anonymous composite types is not implemented")
		}
		return d.compositeInput(ctx, text, env)
	}
	if IsStatisticsType(d.id) {
		return Value{}, sqlstate.New("0A000", "cannot accept a value of type "+d.name)
	}
	if d.id == PgNodeTree {
		return Value{}, sqlstate.New("0A000", "cannot accept a value of type pg_node_tree")
	}
	if d.id == XML {
		return XMLInput(ctx, d, text, env.XMLMode, env)
	}
	if IsFTS(d.id) ||
		d.IsInstalledScalar() ||
		IsCharacter(d.id) ||
		d.id == Char ||
		d.id == Refcursor ||
		d.id == Name ||
		d.id == JSON ||
		d.id == JSONB ||
		d.id == JSONPath {
		if err := ValidateTextInput(text); err != nil {
			return Value{}, err
		}
	} else if !utf8.ValidString(text) || strings.IndexByte(text, 0) >= 0 {
		return Value{}, sqlstate.New("22P02", "invalid textual input")
	}
	if d.IsEnum() {
		return d.enumInput(text, env)
	}
	if c := d.installedCodec(); c != nil {
		return c.input(d, ctx, text, typmod, env)
	}
	if d.IsRange() {
		return d.rangeInput(ctx, text, env)
	}
	if d.IsMultirange() {
		return d.multirangeInput(ctx, text, env)
	}
	switch d.id {
	case Path:
		return d.pathInput(text)
	case Polygon:
		return d.polygonInput(ctx, text)
	case Line:
		return d.lineInput(text, env)
	case Lseg:
		return d.lsegInput(text)
	case Point:
		return d.pointInput(text)
	case Box:
		return d.geometryInput(text, env)
	case TSVector, TSQuery:
		return d.ftsInput(ctx, text, env)
	case Tid:
		return d.tidInput(ctx, text)
	case Macaddr:
		return d.macaddrInput(ctx, text)
	case Macaddr8:
		return d.macaddr8Input(ctx, text)
	case ACLItem:
		return d.aclitemInput(ctx, text, env)
	case Inet, Cidr:
		return d.networkInput(text)
	case Money:
		return d.moneyInput(text, env.MonetaryLocale)
	case Bit, VarBit:
		return d.bitInput(text, typmod)
	case JSON:
		return d.jsonInput(ctx, text)
	case JSONB:
		return d.jsonInput(ctx, text)
	case JSONPath:
		return d.jsonpathInput(ctx, text)
	case Void:
		return VoidValue(d), nil
	case PgSnapshot, TxidSnapshot:
		return d.snapshotInput(text)
	case PgLSN:
		return d.pgLSNInput(text)
	case Oid, Xid, Cid, Xid8:
		return d.oidInput(text)
	case Char:
		if len(text) == 4 && text[0] == '\\' && text[1] >= '0' && text[1] <= '7' && text[2] >= '0' && text[2] <= '7' && text[3] >= '0' && text[3] <= '7' {
			value := byte((text[1]-'0')<<6 | (text[2]-'0')<<3 | (text[3] - '0'))
			if value == 0 {
				return String(d, ""), nil
			}
			return String(d, string([]byte{value})), nil
		}
		if len(text) > 1 {
			text = text[:1]
		}
		return String(d, text), nil
	case Name:
		return String(d, clipName(text)), nil
	case Bytea:
		return d.byteaInput(ctx, text)
	case UUID:
		return d.uuidInput(text)
	case Date:
		return d.civilInput(text, typmod, env)
	case Time, Timetz:
		return d.timeInput(text, typmod, env)
	case Interval:
		return d.intervalInput(ctx, text, typmod, env)
	case Numeric:
		return d.numericInput(text, typmod)
	case Timestamp, Timestamptz:
		return d.civilInput(text, typmod, env)
	case Refcursor, CString:
		return String(d, text), nil
	case Text, BPChar, VarChar:
		return sizeCharacter(String(d, text), typmod, false)
	case Regconfig, Regdictionary:
		return regTSInput(ctx, d, text, env)
	case Regoper, Regoperator:
		if env.Operator == nil {
			return Value{}, fmt.Errorf("operator input lacks catalog authority")
		}
		var id uint32
		var err error
		if d.id == Regoper {
			id, err = env.Operator.ResolveRegoper(ctx, text)
		} else {
			id, err = env.Operator.ResolveRegoperator(ctx, text)
		}
		if err != nil {
			return Value{}, err
		}
		return OperatorValue(d, id)
	case Regproc, Regprocedure:
		if env.Regproc == nil {
			return Value{}, fmt.Errorf("routine alias input lacks catalog authority")
		}
		var n uint32
		var err error
		if d.id == Regprocedure {
			n, err = env.Regproc.ResolveRegprocedure(ctx, text)
		} else {
			n, err = env.Regproc.ResolveRegproc(ctx, text)
		}
		if err != nil {
			return Value{}, err
		}
		return RegprocValue(d, n)
	case Regtype:
		if env.Regtype == nil {
			return Value{}, fmt.Errorf("regtype input lacks catalog authority")
		}
		n, err := env.Regtype.ResolveRegtype(ctx, text)
		if err != nil {
			return Value{}, err
		}
		return RegtypeValue(d, n)
	case Regrole:
		return d.regroleInput(ctx, text, env)
	case Regcollation, Regnamespace:
		return d.regObjectInput(ctx, text, env)
	case Regclass:
		if env.Regclass != nil {
			n, err := env.Regclass.ResolveRegclass(ctx, text)
			if err != nil {
				return Value{}, err
			}
			return String(d, strconv.FormatUint(uint64(n), 10)), nil
		}
		n, err := strconv.ParseUint(text, 10, 32)
		if err != nil {
			return Value{}, fmt.Errorf("regclass input lacks catalog authority")
		}
		return String(d, strconv.FormatUint(n, 10)), nil
	case Bool:
		s := strings.ToLower(trim(text))
		if s == "1" {
			return Boolean(d, true), nil
		}
		if s == "0" {
			return Boolean(d, false), nil
		}
		if s != "" && s != "o" {
			for _, p := range []string{"true", "yes", "on"} {
				if strings.HasPrefix(p, s) {
					return Boolean(d, true), nil
				}
			}
			for _, p := range []string{"false", "no", "off"} {
				if strings.HasPrefix(p, s) {
					return Boolean(d, false), nil
				}
			}
		}
		return Value{}, sqlstate.New("22P02", fmt.Sprintf("invalid input syntax for type boolean: \"%s\"", text))
	case Int2, Int4, Int8:
		return d.integerInput(text)
	case Circle:
		return d.circleInput(text)
	case Float4, Float8:
		return d.floatInput(text)
	}
	return Value{}, fmt.Errorf("missing input provider")
}

func digit(c byte, base uint64) (uint64, bool) {
	var n uint64
	switch {
	case c >= '0' && c <= '9':
		n = uint64(c - '0')
	case c >= 'a' && c <= 'f':
		n = uint64(c - 'a' + 10)
	case c >= 'A' && c <= 'F':
		n = uint64(c - 'A' + 10)
	default:
		return 0, false
	}
	return n, n < base
}

func (d *Descriptor) integerInput(text string) (Value, error) {
	name, limit := "integer", uint64(2147483648)
	if d.id == Int2 {
		name, limit = "smallint", 32768
	}
	if d.id == Int8 {
		name, limit = "bigint", uint64(1)<<63
	}
	invalid := func() (Value, error) {
		return Value{}, sqlstate.New("22P02", fmt.Sprintf("invalid input syntax for type %s: \"%s\"", name, text))
	}
	overflow := func() (Value, error) {
		return Value{}, sqlstate.New("22003", fmt.Sprintf("value \"%s\" is out of range for type %s", text, name))
	}
	s := text
	for len(s) > 0 && space(s[0]) {
		s = s[1:]
	}
	negative := false
	if len(s) > 0 && (s[0] == '+' || s[0] == '-') {
		negative, s = s[0] == '-', s[1:]
	}
	base, prefixed := uint64(10), false
	if len(s) >= 2 && s[0] == '0' {
		switch s[1] {
		case 'x', 'X':
			base, prefixed = 16, true
		case 'o', 'O':
			base, prefixed = 8, true
		case 'b', 'B':
			base, prefixed = 2, true
		}
		if prefixed {
			s = s[2:]
		}
	}
	var n uint64
	digits, previous := 0, false
	for i := range len(s) {
		c := s[i]
		if c == '_' {
			if (!previous && !(prefixed && i == 0)) || i+1 == len(s) {
				return invalid()
			}
			if _, ok := digit(s[i+1], base); !ok {
				return invalid()
			}
			previous = false
			continue
		}
		v, ok := digit(c, base)
		if !ok {
			if digits == 0 {
				return invalid()
			}
			rest := s[i:]
			for len(rest) > 0 && space(rest[0]) {
				rest = rest[1:]
			}
			if rest != "" {
				return invalid()
			}
			break
		}
		// Match release parsing order: check the accumulated prefix before
		// multiplying, then reject final range only after trailing syntax.
		if n > limit/base {
			return overflow()
		}
		n = n*base + v
		digits++
		previous = true
	}
	if digits == 0 {
		return invalid()
	}
	if n > limit || !negative && n == limit {
		return overflow()
	}
	value := int64(n)
	if negative {
		value = -value
	}
	return Integer(d, value)
}
