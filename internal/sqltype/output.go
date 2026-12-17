package sqltype

import (
	"context"
	"fmt"
	"strconv"

	"stuntgres/internal/sqlstate"
)

func (d *Descriptor) Output(ctx context.Context, v Value) (string, error) {
	return d.OutputWithEnvironment(ctx, v, OutputEnvironment{})
}

func (d *Descriptor) OutputWithEnvironment(ctx context.Context, v Value, env OutputEnvironment) (string, error) {
	return d.outputWithPurpose(ctx, v, env, implicitTypeIO)
}

// OutputEnteredTypeIO is the output counterpart of InputEnteredTypeIO. The
// explicit routine owner, not a recursive array/domain/composite wrapper, owns
// the already-entered leaf.
func (d *Descriptor) OutputEnteredTypeIO(ctx context.Context, v Value, env OutputEnvironment) (string, error) {
	if !d.IsInstalledScalar() {
		return "", fmt.Errorf("stuntgres: entered type output requires an exact installed scalar leaf")
	}
	return d.outputWithPurpose(ctx, v, env, enteredTypeIOLeaf)
}

func (d *Descriptor) outputWithPurpose(ctx context.Context, v Value, env OutputEnvironment, purpose typeIOPurpose) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if d == nil || v.typ != d || v.null {
		return "", fmt.Errorf("invalid output value")
	}
	if purpose != enteredTypeIOLeaf && env.TypeIO != nil && d.IsInstalledScalar() {
		body, err := env.TypeIO.EnterTypeIO(ctx, d, TypeIOOutput)
		if err != nil {
			return "", err
		}
		defer body.Leave()
	}
	if d.id == AnyArray && d.Usage().CatalogNullUsage() {
		return v.statisticArrayOutput(ctx, env)
	}
	if d.id == PgDDLCommand {
		return "", sqlstate.New("0A000", "cannot display a value of type pg_ddl_command")
	}
	if c := d.installedCodec(); c != nil && c.noIO {
		return c.output(d, ctx, v, env)
	}
	if d.IsDomain() {
		v.typ = d.BaseType()
		return v.typ.OutputWithEnvironment(ctx, v, env)
	}
	if d.id == XML {
		return d.xmlOutput(ctx, v, env, false)
	}
	if IsStatisticsType(d.id) {
		return d.statisticsOutput(ctx, v, env)
	}
	if d.IsCatalogVector() {
		return d.catalogVectorOutput(ctx, v)
	}
	if d.IsArray() {
		return d.arrayOutput(ctx, v, env)
	}
	if d.IsDeferredRecord() && v.compositePayload() != nil && v.compositePayload().shape != nil {
		v.typ = v.compositePayload().shape
		return v.typ.OutputWithEnvironment(ctx, v, env)
	}
	if d.IsComposite() {
		return d.compositeOutput(ctx, v, env)
	}
	if d.IsEnum() {
		return d.enumOutput(v)
	}
	if c := d.installedCodec(); c != nil {
		return c.output(d, ctx, v, env)
	}
	if d.IsRange() {
		return v.rangeOutput(ctx, env)
	}
	if d.IsMultirange() {
		return v.multirangeOutput(ctx, env)
	}
	switch d.id {
	case Path:
		return pathOutput(v, env)
	case Polygon:
		return d.polygonOutput(ctx, v, env)
	case Box, Point, Line, Lseg:
		return d.geometryOutput(v, env)
	case Circle:
		return circleOutput(v.circlePayload(), env), nil
	case TSVector, TSQuery:
		return d.ftsOutput(v)
	case Tid:
		return tidOutput(v)
	case Macaddr:
		return macaddrOutput(v)
	case Macaddr8:
		return macaddr8Output(v)
	case ACLItem:
		return v.aclitemOutput(env)
	case Inet, Cidr:
		if !v.network.valid(d.id == Cidr) {
			return "", fmt.Errorf("invalid network value")
		}
		return v.network.output(d.id == Cidr), nil
	case Money:
		return moneyOutput(v.integer, env.MonetaryLocale), nil
	case Bit, VarBit:
		return v.text, nil
	case PgNodeTree:
		if v.treeKey {
			return v.text, nil
		}
		if v.treePayload() == nil {
			return "", fmt.Errorf("missing structural tree payload")
		}
		return v.treePayload().output(ctx)
	case Void:
		return "", nil
	case Oid, Xid, Cid:
		return strconv.FormatUint(uint64(v.oid), 10), nil
	case PgSnapshot, TxidSnapshot:
		s, err := v.Snapshot()
		if err != nil {
			return "", err
		}
		return s.String(), nil
	case PgLSN:
		return pgLSNOutput(uint64(v.integer)), nil
	case Xid8:
		return strconv.FormatUint(uint64(v.integer), 10), nil
	case Bytea:
		return byteaOutput(v.text, env.ByteaOutput)
	case UUID:
		return uuidOutput(v.uuid), nil
	case Date:
		return dateStyledOutput(v.integer, env.DateStyle), nil
	case Time:
		return timeOutput(v.integer), nil
	case Timetz:
		return timeOutput(v.integer) + zoneOffsetOutput(-v.west), nil
	case Interval:
		return intervalOutput(v, env.IntervalStyle)
	case Numeric:
		return numericOutput(v), nil
	case Timestamp:
		return timestampStyledOutput(v.integer, env.DateStyle, "", 0, false), nil
	case Timestamptz:
		return timestamptzOutput(v.integer, env), nil
	case Int2, Int4, Int8:
		return strconv.FormatInt(v.integer, 10), nil
	case Float4, Float8:
		return floatOutputWithEnvironment(v.floating, d.id, env), nil
	case Char:
		if len(v.text) > 0 && v.text[0] >= 128 {
			return fmt.Sprintf("\\%03o", v.text[0]), nil
		}
		return v.text, nil
	case Regtype:
		id, err := v.TypeOID()
		if err != nil {
			return "", err
		}
		if env.Regtype != nil {
			return env.Regtype.FormatRegtype(id)
		}
		return strconv.FormatUint(uint64(id), 10), nil
	case Regrole:
		id, err := v.RoleOID()
		if err != nil {
			return "", err
		}
		if env.Regrole != nil {
			return env.Regrole.FormatRegrole(id)
		}
		return strconv.FormatUint(uint64(id), 10), nil
	case Regconfig, Regdictionary:
		id, err := v.RegTSOID()
		if err != nil {
			return "", err
		}
		if id == 0 || env.RegTS == nil {
			return regTSNumericOutput(id), nil
		}
		if d.id == Regconfig {
			return env.RegTS.FormatRegconfig(id)
		}
		return env.RegTS.FormatRegdictionary(id)
	case Regoper, Regoperator:
		id, err := v.OperatorOID()
		if err != nil {
			return "", err
		}
		if env.Operator == nil {
			return strconv.FormatUint(uint64(id), 10), nil
		}
		if d.id == Regoper {
			return env.Operator.FormatRegoper(id)
		}
		return env.Operator.FormatRegoperator(id)
	case Regcollation, Regnamespace:
		return d.regObjectOutput(v, env)
	case Regproc, Regprocedure:
		id, err := v.ProcedureOID()
		if err != nil {
			return "", err
		}
		if env.Regproc == nil {
			return "", fmt.Errorf("missing regproc output snapshot")
		}
		if d.id == Regprocedure {
			return env.Regproc.FormatRegprocedure(id)
		}
		return env.Regproc.FormatRegproc(id)
	case Regclass:
		if env.Regclass != nil {
			if v.integer == 1 {
				return env.Regclass.FormatRegclass(v.oid)
			}
			n, err := strconv.ParseUint(v.text, 10, 32)
			if err != nil {
				return "", err
			}
			return env.Regclass.FormatRegclass(uint32(n))
		}
		return v.Text()
	case Refcursor, Text, BPChar, VarChar, Name, JSON, CString:
		return v.text, nil
	case JSONB:
		if v.jsonbPayload() == nil {
			return "", fmt.Errorf("missing JSONB payload")
		}
		return v.text, nil
	case JSONPath:
		if v.jsonpathPayload() == nil {
			return "", fmt.Errorf("missing JSONPath payload")
		}
		return v.text, nil
	case Bool:
		if v.boolean {
			return "t", nil
		}
		return "f", nil
	}
	return "", fmt.Errorf("missing output provider")
}
func (d *Descriptor) SQLLiteral(ctx context.Context, v Value) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if v.typ != d || !d.Concrete() {
		return "", fmt.Errorf("invalid literal value")
	}
	if v.null {
		if IsSnapshot(d.BaseType().id) {
			return "NULL::" + d.BaseType().name, nil
		}
		if d.BaseType().id == PgLSN {
			return "NULL::pg_lsn", nil
		}
		if IsNetwork(d.BaseType().id) || d.BaseType().id == Tid || d.BaseType().id == Macaddr || d.BaseType().id == Macaddr8 {
			return "CAST(NULL AS " + d.BaseType().SQLName() + ")", nil
		}
		if d.BaseType().id == Money {
			return "CAST(NULL AS money)", nil
		}
		return "NULL", nil
	}
	if d.IsDomain() {
		v.typ = d.BaseType()
		return v.typ.SQLLiteral(ctx, v)
	}
	if d.id == XML {
		return xmlLiteral(ctx, v)
	}
	if d.IsComposite() {
		text, err := d.compositeOutput(ctx, v, OutputEnvironment{})
		if err != nil {
			return "", err
		}
		return QuoteLiteral(text), nil
	}
	if d.IsCatalogVector() {
		text, err := d.catalogVectorOutput(ctx, v)
		if err != nil {
			return "", err
		}
		return "'" + text + "'", nil
	}
	if d.IsArray() || d.IsEnum() {
		var text string
		var err error
		if d.IsArray() {
			text, err = arrayPayloadOutput(ctx, v, d.element, OutputEnvironment{}, d.IsBuiltinGeometryCompanion())
		} else {
			text, err = d.enumOutput(v)
		}
		if err != nil {
			return "", err
		}
		return QuoteLiteral(text), nil
	}
	if d.IsRange() || d.IsMultirange() {
		text, err := d.Output(ctx, v)
		if err != nil {
			return "", err
		}
		return QuoteLiteral(text), nil
	}
	if c := d.installedCodec(); c != nil {
		if c.sqlLiteral != nil {
			return c.sqlLiteral(d, v)
		}
		text, err := c.output(d, ctx, v, OutputEnvironment{})
		if err != nil {
			return "", err
		}
		if c.literal == literalEscaped {
			return QuoteLiteral(text), nil
		}
		return "'" + text + "'", nil
	}
	switch d.id {
	case Path:
		text, err := formatPath(v, OutputEnvironment{}, true)
		if err != nil {
			return "", err
		}
		return "'" + text + "'", nil
	case Polygon:
		text, err := d.formatPolygon(ctx, v, OutputEnvironment{}, true)
		if err != nil {
			return "", err
		}
		return "'" + text + "'", nil
	case Box, Point, Line, Lseg:
		text, err := d.geometryOutput(v, OutputEnvironment{})
		if err != nil {
			return "", err
		}
		return "'" + text + "'", nil
	case Circle:
		if v.circlePayload().radius < 0 {
			return circleConstructorLiteral(v.circlePayload()), nil
		}
		return "'" + circleOutput(v.circlePayload(), OutputEnvironment{}) + "'", nil
	case TSVector, TSQuery:
		text, err := d.ftsOutput(v)
		if err != nil {
			return "", err
		}
		if d.id == TSQuery {
			text, err = v.ftsQueryPayload().InputText(ctx)
			if err != nil {
				return "", err
			}
		}
		return QuoteLiteral(text), nil
	case Tid:
		text, err := tidOutput(v)
		if err != nil {
			return "", err
		}
		return "TID '" + text + "'", nil
	case Macaddr:
		text, err := macaddrOutput(v)
		if err != nil {
			return "", err
		}
		return "MACADDR '" + text + "'", nil
	case Macaddr8:
		text, err := macaddr8Output(v)
		if err != nil {
			return "", err
		}
		return "MACADDR8 '" + text + "'", nil
	case Inet, Cidr:
		text, err := d.Output(ctx, v)
		if err != nil {
			return "", err
		}
		return d.sql + " '" + text + "'", nil
	case Money:
		return "MONEY '" + moneyOutput(v.integer, Locale{}) + "'", nil
	case Bit, VarBit:
		return "B'" + v.text + "'", nil
	case Bytea:
		return byteaHex(v.text, true), nil
	case UUID:
		return "'" + uuidOutput(v.uuid) + "'", nil
	case Date:
		return "'" + dateOutput(v.integer) + "'", nil
	case Time:
		return "'" + timeOutput(v.integer) + "'", nil
	case Timetz:
		return timetzSQLLiteral(v), nil
	case Timestamptz:
		if v.integer == timestampEnd {
			return "TIMESTAMPTZ(0) '294276-12-31 23:59:59.999999+00'", nil
		}
		return "'" + timestamptzOutput(v.integer, OutputEnvironment{}) + "'", nil
	case Interval:
		return "INTERVAL '" + intervalCanonical(v) + "'", nil
	case Timestamp:
		if v.integer == timestampEnd {
			return "TIMESTAMP(0) '294276-12-31 23:59:59.999999'", nil
		}
		return "'" + timestampOutput(v.integer) + "'", nil
	case Char:
		text, err := d.Output(ctx, v)
		if err != nil {
			return "", err
		}
		return QuoteLiteral(text), nil
	case Regtype:
		id, err := v.TypeOID()
		if err != nil {
			return "", err
		}
		return "'" + strconv.FormatUint(uint64(id), 10) + "'", nil
	case Regrole:
		id, err := v.RoleOID()
		if err != nil {
			return "", err
		}
		return "'" + strconv.FormatUint(uint64(id), 10) + "'", nil
	case Regconfig, Regdictionary:
		id, err := v.RegTSOID()
		if err != nil {
			return "", err
		}
		return "'" + regTSNumericOutput(id) + "'", nil
	case Regoper, Regoperator:
		id, err := v.OperatorOID()
		if err != nil {
			return "", err
		}
		return "'" + strconv.FormatUint(uint64(id), 10) + "'", nil
	case Regcollation, Regnamespace:
		id, err := v.ObjectOID()
		if err != nil {
			return "", err
		}
		return "'" + strconv.FormatUint(uint64(id), 10) + "'", nil
	case Regproc, Regprocedure:
		id, err := v.ProcedureOID()
		if err != nil {
			return "", err
		}
		return "'" + strconv.FormatUint(uint64(id), 10) + "'", nil
	case Regclass:
		text, err := v.Text()
		if err != nil {
			return "", err
		}
		return QuoteLiteral(text), nil
	case Refcursor, Text, BPChar, VarChar, Name, JSON, CString:
		return QuoteLiteral(v.text), nil
	case JSONB, JSONPath:
		text, err := d.Output(ctx, v)
		if err != nil {
			return "", err
		}
		return QuoteLiteral(text), nil
	case PgLSN:
		return "'" + pgLSNOutput(uint64(v.integer)) + "'::pg_lsn", nil
	case PgSnapshot, TxidSnapshot:
		s, err := v.Snapshot()
		if err != nil {
			return "", err
		}
		return "'" + s.String() + "'::" + d.BaseType().name, nil
	case Oid, Xid, Cid, Xid8, Float4, Float8, Numeric:
		text, err := d.Output(ctx, v)
		if err != nil {
			return "", err
		}
		return "'" + text + "'", nil
	case Bool:
		if v.boolean {
			return "TRUE", nil
		}
		return "FALSE", nil
	}
	return d.Output(ctx, v)
}
