package sqltype

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"strconv"
	"stuntgres/internal/fts"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/xml"
)

// binaryReceive reports consumed bytes separately: array/record members require
// exact consumption, while PostgreSQL range bounds deliberately permit padding.
func (d *Descriptor) BinaryInputWithEnvironment(ctx context.Context, p []byte, typmod int32, env InputEnvironment) (Value, error) {
	v, n, err := d.binaryReceive(ctx, p, typmod, env)
	if err == nil && n != len(p) {
		err = sqlstate.New("22P03", "incorrect binary data format")
	}
	return v, err
}
func binaryShort() error     { return sqlstate.New("08P01", "insufficient data left in message") }
func binaryByteShort() error { return sqlstate.New("08P01", "no data left in message") }
func (d *Descriptor) binaryReceive(ctx context.Context, p []byte, typmod int32, env InputEnvironment) (v Value, n int, err error) {
	if err = ctx.Err(); err != nil {
		return
	}
	if d != nil && d.id == PgDDLCommand {
		return v, 0, sqlstate.New("0A000", "cannot accept a value of type pg_ddl_command")
	}
	if d == nil || !d.Concrete() || !d.validTypmod(typmod) {
		return v, 0, fmt.Errorf("invalid binary input usage")
	}
	if d.IsDomain() {
		base := d.Usage().BaseUsage()
		v, n, err = base.Type.binaryReceive(ctx, p, base.Typmod, env)
		if err == nil {
			err = d.CheckDomainInput(ctx, v, env)
		}
		if err == nil {
			v, err = d.Wrap(v)
		}
		return
	}
	if d.id == XML {
		v, err = xmlInput(ctx, d, string(p), xml.Options{Mode: env.XMLMode, InputKind: xml.Binary}, env)
		return v, len(p), err
	}
	if d.IsCatalogVector() {
		return v, 0, d.unsupportedBinaryProvider(false)
	}
	if d.IsArray() {
		if d.IsBuiltinTextStorageCompanion() {
			return v, 0, d.unsupportedBinaryProvider(false)
		}
		return d.binaryArray(ctx, p, typmod, env)
	}
	if d.IsComposite() {
		return d.binaryComposite(ctx, p, env)
	}
	if d.IsRange() {
		return d.binaryRange(ctx, p, env)
	}
	if d.IsMultirange() {
		return d.binaryMultirange(ctx, p, env)
	}
	if d.IsEnum() {
		text, decodeErr := env.DecodeTransport(ctx, string(p))
		if err = decodeErr; err != nil {
			return
		}
		v, err = d.enumInput(text, env)
		return v, len(p), err
	}
	if d.id == Macaddr {
		if len(p) < 6 {
			return v, 0, binaryByteShort()
		}
		address := uint64(p[0])<<40 | uint64(p[1])<<32 | uint64(p[2])<<24 | uint64(p[3])<<16 | uint64(p[4])<<8 | uint64(p[5])
		v, err = MACADDRValue(d, address)
		return v, 6, err
	}
	if d.id == Path {
		return d.binaryPath(ctx, p)
	}
	if d.id == Polygon {
		return d.binaryPolygon(ctx, p)
	}
	size := scalarLayoutFor(d.id).fixedWire
	if size > len(p) {
		if size == 1 {
			return v, 0, binaryByteShort()
		}
		return v, 0, binaryShort()
	}
	v = Value{typ: d}
	n = size
	switch d.id {
	case Bool:
		v.boolean = p[0] != 0
	case Char:
		if p[0] != 0 {
			v.text = string(p[:1])
		}
	case Int2:
		v.integer = int64(int16(binary.BigEndian.Uint16(p)))
	case Int4:
		v.integer = int64(int32(binary.BigEndian.Uint32(p)))
	case Int8, Xid8, PgLSN, Money:
		v.integer = int64(binary.BigEndian.Uint64(p))
	case Oid, Xid, Cid, Regtype, Regrole, Regoper, Regoperator, Regproc, Regprocedure, Regcollation, Regnamespace, Regconfig, Regdictionary:
		v.oid = binary.BigEndian.Uint32(p)
		if d.id == Regtype || d.id == Regrole || IsOperatorAlias(d.id) || IsRoutineAlias(d.id) || IsRegObjectAlias(d.id) || IsRegTS(d.id) {
			v.integer = 1
		}
	case Regclass:
		v.oid, v.integer = binary.BigEndian.Uint32(p), 1
		v.text = strconv.FormatUint(uint64(v.oid), 10)
	case Float4:
		v = float4FromBits(d, binary.BigEndian.Uint32(p))
	case Float8:
		v.floating = math.Float64frombits(binary.BigEndian.Uint64(p))
	case Point:
		v = pointValue(d, math.Float64frombits(binary.BigEndian.Uint64(p)), math.Float64frombits(binary.BigEndian.Uint64(p[8:])))
	case Line, Lseg, Box:
		// LINE carries A, B and C; LSEG and BOX carry both endpoints in wire
		// order. Only BOX normalizes corners on receive.
		var coordinates [4]float64
		count := 4
		if d.id == Line {
			count = 3
		}
		for i := range count {
			coordinates[i] = math.Float64frombits(binary.BigEndian.Uint64(p[8*i:]))
		}
		if d.id == Line {
			if boxFuzzyEqual(coordinates[0], 0) && boxFuzzyEqual(coordinates[1], 0) {
				return v, 0, sqlstate.New("22P03", "invalid line specification: A and B cannot both be zero")
			}
		} else if d.id == Box {
			for i := range 2 {
				if compareFloats(coordinates[i], coordinates[i+2]) < 0 {
					coordinates[i], coordinates[i+2] = coordinates[i+2], coordinates[i]
				}
			}
		}
		v.payload = &geometryPayload{coordinates: coordinates}
	case Circle:
		v.payload = circleDatum{
			math.Float64frombits(binary.BigEndian.Uint64(p)),
			math.Float64frombits(binary.BigEndian.Uint64(p[8:])),
			math.Float64frombits(binary.BigEndian.Uint64(p[16:])),
		}
		if v.circlePayload().radius < 0 {
			err = sqlstate.New("22P03", "invalid radius in external \"circle\" value")
		}
	case UUID:
		copy(v.uuid[:], p[:16])
	case Date:
		days := int64(int32(binary.BigEndian.Uint32(p)))
		if days == math.MaxInt32 {
			days = TimestampPositiveInfinity
		} else if days == math.MinInt32 {
			days = TimestampNegativeInfinity
		}
		v, err = DateValue(d, days)
	case Time:
		v, err = TimeValue(d, int64(binary.BigEndian.Uint64(p)))
		if err == nil {
			v.integer = roundTimestamp(v.integer, typmod)
		}
	case Timetz:
		// Receive validates the clock before reading the narrower binary zone.
		// Generic TimetzValue also admits explicitly configured POSIX offsets.
		v, err = TimeValue(d, int64(binary.BigEndian.Uint64(p)))
		if err != nil {
			return
		}
		if len(p) < 12 {
			return v, n, binaryShort()
		}
		west := int32(binary.BigEndian.Uint32(p[8:]))
		if west <= -16*60*60 || west >= 16*60*60 {
			return v, n, sqlstate.New("22009", "time zone displacement out of range")
		}
		v.west = west
		v.integer = roundTimestamp(v.integer, typmod)
		n = 12
	case Timestamp, Timestamptz:
		v, err = TimestampValue(d, int64(binary.BigEndian.Uint64(p)))
		if err == nil {
			v.integer = roundTimestamp(v.integer, typmod)
		}
	case Interval:
		v.integer = int64(binary.BigEndian.Uint64(p))
		v.days = int32(binary.BigEndian.Uint32(p[8:]))
		v.months = int32(binary.BigEndian.Uint32(p[12:]))
		v, err = adjustInterval(v, typmod)
	case Bytea:
		v.text = string(p)
		n = len(p)
	case Refcursor, Text, VarChar, BPChar, Name, JSON, JSONB, JSONPath:
		data := p
		if d.id == JSONB || d.id == JSONPath {
			if len(p) == 0 {
				return v, 0, binaryShort()
			}
			if p[0] != 1 {
				message := fmt.Sprintf("unsupported jsonb version number %d", p[0])
				if d.id == JSONPath {
					message = fmt.Sprintf("unsupported jsonpath version number: %d", p[0])
				}
				return v, 0, sqlstate.New("XX000", message)
			}
			data = p[1:]
		}
		text, decodeErr := env.DecodeTransport(ctx, string(data))
		if err = decodeErr; err != nil {
			return
		}
		switch d.id {
		case Name:
			if len(text) >= 64 {
				return v, 0, &sqlstate.Error{
					Severity:            "ERROR",
					SeverityUnlocalized: "ERROR",
					Code:                "42622",
					Message:             "identifier too long",
					Detail:              "Identifier must be less than 64 characters.",
				}
			}
			v.text = text
		case Refcursor:
			v = String(d, text)
		case Text, VarChar, BPChar:
			v, err = sizeCharacter(String(d, text), typmod, false)
		case JSON, JSONB:
			v, err = d.jsonInput(ctx, text)
		case JSONPath:
			v, err = d.jsonpathInput(ctx, text)
		}
		n = len(p)
	case TSVector:
		vector, consumed, parseErr := fts.ParseVectorBinary(ctx, p, func(raw string) (string, error) {
			return env.DecodeTransport(ctx, raw)
		})
		if parseErr != nil {
			return v, 0, parseErr
		}
		v, err = TSVectorValue(d, vector)
		return v, consumed, err
	case Numeric:
		return d.binaryNumeric(p, typmod)
	case Bit, VarBit:
		return d.binaryBits(p, typmod)
	case Inet, Cidr:
		return d.binaryNetwork(p)
	case PgNDistinct, PgDependencies, PgMCVList:
		return v, 0, sqlstate.New("0A000", "cannot accept a value of type "+d.name)
	case PgNodeTree:
		return v, 0, sqlstate.New("0A000", "cannot accept a value of type pg_node_tree")
	case Void:
		n = 0
	default:
		return v, 0, d.missingBinaryProvider(false)
	}
	return
}

// binaryGeometryPointCount applies PostgreSQL's varlena limit to an untrusted
// path/polygon point count and refuses to size an allocation the payload cannot
// fill. PostgreSQL reads the count before the points, so short data is reported
// only once a point is read.
func binaryGeometryPointCount(ctx context.Context, r *binarySlice, limit int32, message string) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	count, err := r.int32()
	if err != nil {
		return 0, err
	}
	if count <= 0 || count >= limit {
		return 0, sqlstate.New("22P03", message)
	}
	if int64(count) > int64(len(r.data)-r.at)/16 {
		return 0, binaryShort()
	}
	return int(count), nil
}

// PostgreSQL 18.6 path_recv reads a closed byte, the int32 count and the
// points; its bound is (INT_MAX - offsetof(PATH, p)) / sizeof(Point), where
// offsetof(PATH, p) is 16 and sizeof(Point) is 16.
func (d *Descriptor) binaryPath(ctx context.Context, p []byte) (Value, int, error) {
	if len(p) == 0 {
		return Value{}, 0, binaryByteShort()
	}
	r := binarySlice{data: p, at: 1}
	count, err := binaryGeometryPointCount(ctx, &r, 134217726, `invalid number of points in external "path" value`)
	if err != nil {
		return Value{}, 0, err
	}
	points := make([][2]float64, count)
	for i := range points {
		if err := ctx.Err(); err != nil {
			return Value{}, 0, err
		}
		if points[i][0], err = r.float8(); err != nil {
			return Value{}, 0, err
		}
		if points[i][1], err = r.float8(); err != nil {
			return Value{}, 0, err
		}
	}
	return Value{typ: d, payload: &pathPayload{closed: p[0] != 0, points: points}}, r.at, nil
}

// path_recv normalizes the closed flag; poly_recv instead bounds its count by
// (INT_MAX - offsetof(POLYGON, p)) / sizeof(Point), where the offset is 40.
func (d *Descriptor) binaryPolygon(ctx context.Context, p []byte) (Value, int, error) {
	r := binarySlice{data: p}
	count, err := binaryGeometryPointCount(ctx, &r, 134217725, `invalid number of points in external "polygon" value`)
	if err != nil {
		return Value{}, 0, err
	}
	points := make([]polygonPoint, count)
	for i := range points {
		if err := ctx.Err(); err != nil {
			return Value{}, 0, err
		}
		if points[i].x, err = r.float8(); err != nil {
			return Value{}, 0, err
		}
		if points[i].y, err = r.float8(); err != nil {
			return Value{}, 0, err
		}
	}
	return Value{typ: d, payload: &polygonPayload{points: points}}, r.at, nil
}
func binary16(dst []byte, n uint16) []byte { return binary.BigEndian.AppendUint16(dst, n) }
func binary32(dst []byte, n uint32) []byte { return binary.BigEndian.AppendUint32(dst, n) }
func binary64(dst []byte, n uint64) []byte { return binary.BigEndian.AppendUint64(dst, n) }

// appendBinaryFixedWidth appends the wire word selected by a scalar layout row.
func appendBinaryFixedWidth(dst []byte, width int, n uint64) ([]byte, error) {
	switch width {
	case 2:
		return binary16(dst, uint16(n)), nil
	case 4:
		return binary32(dst, uint32(n)), nil
	case 8:
		return binary64(dst, n), nil
	}
	return dst, fmt.Errorf("stuntgres: invalid fixed binary width %d", width)
}
func (d *Descriptor) AppendBinaryWithEnvironment(ctx context.Context, dst []byte, v Value, env OutputEnvironment) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return dst, err
	}
	if d != nil && d.id == PgDDLCommand && v.typ == d && !v.null {
		return dst, sqlstate.New("0A000", "cannot display a value of type pg_ddl_command")
	}
	if d == nil || !d.Concrete() || v.typ != d || v.null {
		return dst, fmt.Errorf("invalid binary output value")
	}
	if d.IsDomain() {
		base := d.Usage().BaseUsage()
		v.typ = base.Type
		return base.Type.AppendBinaryWithEnvironment(ctx, dst, v, env)
	}
	if d.id == XML {
		text, err := d.xmlOutput(ctx, v, env, true)
		if err != nil {
			return dst, err
		}
		return env.AppendTransport(ctx, dst, text)
	}
	if d.IsCatalogVector() {
		return dst, d.unsupportedBinaryProvider(true)
	}
	if d.IsArray() {
		if d.IsBuiltinTextStorageCompanion() {
			return dst, d.unsupportedBinaryProvider(true)
		}
		return d.appendBinaryArray(ctx, dst, v, env)
	}
	if d.IsComposite() {
		return d.appendBinaryComposite(ctx, dst, v, env)
	}
	if d.IsRange() {
		return d.appendBinaryRange(ctx, dst, v.rangeDatum, env)
	}
	if d.IsMultirange() {
		return d.appendBinaryMultirange(ctx, dst, v, env)
	}
	if d.IsEnum() {
		text, err := d.enumOutput(v)
		if err != nil {
			return dst, err
		}
		return env.AppendTransport(ctx, dst, text)
	}
	switch d.id {
	case Bool:
		if v.boolean {
			return append(dst, 1), nil
		}
		return append(dst, 0), nil
	case Char:
		b := byte(0)
		if v.text != "" {
			b = v.text[0]
		}
		return append(dst, b), nil
	case Int2, Int4, Int8, Xid8, PgLSN, Money, Time, Timestamp, Timestamptz:
		return appendBinaryFixedWidth(dst, scalarLayoutFor(d.id).fixedWire, uint64(v.integer))
	case Date:
		n := v.integer
		if n == TimestampPositiveInfinity {
			n = math.MaxInt32
		} else if n == TimestampNegativeInfinity {
			n = math.MinInt32
		}
		return appendBinaryFixedWidth(dst, scalarLayoutFor(d.id).fixedWire, uint64(n))
	case Timetz:
		return binary32(binary64(dst, uint64(v.integer)), uint32(v.west)), nil
	case Interval:
		return binary32(binary32(binary64(dst, uint64(v.integer)), uint32(v.days)), uint32(v.months)), nil
	case Oid, Xid, Cid, Regtype, Regproc, Regprocedure, Regrole, Regoper, Regoperator, Regcollation, Regnamespace, Regconfig, Regdictionary:
		return appendBinaryFixedWidth(dst, scalarLayoutFor(d.id).fixedWire, uint64(v.oid))
	case Regclass:
		if v.integer == 1 {
			return binary32(dst, v.oid), nil
		}
		n, err := strconv.ParseUint(v.text, 10, 32)
		return binary32(dst, uint32(n)), err
	case Float4:
		return appendBinaryFixedWidth(dst, scalarLayoutFor(d.id).fixedWire, uint64(v.float4Bits()))
	case Float8:
		return appendBinaryFixedWidth(dst, scalarLayoutFor(d.id).fixedWire, math.Float64bits(v.floating))
	case Circle:
		dst = binary64(dst, math.Float64bits(v.circlePayload().x))
		dst = binary64(dst, math.Float64bits(v.circlePayload().y))
		return binary64(dst, math.Float64bits(v.circlePayload().radius)), nil
	case Point:
		x, y := pointCoordinates(v)
		return binary64(binary64(dst, math.Float64bits(x)), math.Float64bits(y)), nil
	case Line, Lseg, Box:
		if v.geometryPayload() == nil {
			return dst, fmt.Errorf("missing geometry payload")
		}
		coordinates := v.geometryPayload().coordinates
		count := 4
		if d.id == Line {
			count = 3
		}
		for _, n := range coordinates[:count] {
			dst = binary64(dst, math.Float64bits(n))
		}
		return dst, nil
	case Path:
		if v.pathPayload() == nil || len(v.pathPayload().points) == 0 {
			return dst, fmt.Errorf("missing PATH payload")
		}
		closed := byte(0)
		if v.pathPayload().closed {
			closed = 1
		}
		dst = binary32(append(dst, closed), uint32(len(v.pathPayload().points)))
		for _, point := range v.pathPayload().points {
			dst = binary64(binary64(dst, math.Float64bits(point[0])), math.Float64bits(point[1]))
		}
		return dst, nil
	case Polygon:
		if !v.validPolygon() {
			return dst, fmt.Errorf("invalid polygon payload")
		}
		dst = binary32(dst, uint32(len(v.polygonPayload().points)))
		for _, point := range v.polygonPayload().points {
			dst = binary64(binary64(dst, math.Float64bits(point.x)), math.Float64bits(point.y))
		}
		return dst, nil
	case UUID:
		return append(dst, v.uuid[:]...), nil
	case Macaddr:
		address, err := v.MACADDR()
		if err != nil {
			return dst, err
		}
		dst = binary16(dst, uint16(address>>32))
		return binary32(dst, uint32(address)), nil
	case Refcursor, Text, VarChar, BPChar, Name, JSON:
		return env.AppendTransport(ctx, dst, v.text)
	case Bytea:
		return append(dst, v.text...), nil
	case JSONB, JSONPath:
		start := len(dst)
		dst = append(dst, 1)
		text, err := d.OutputWithEnvironment(ctx, v, env)
		if err == nil {
			dst, err = env.AppendTransport(ctx, dst, text)
		}
		if err != nil {
			return dst[:start], err
		}
		return dst, nil
	case TSVector:
		if !v.validFTS() {
			return dst, fmt.Errorf("invalid tsvector payload")
		}
		return v.ftsVectorPayload().AppendBinary(ctx, dst, func(out []byte, word string) ([]byte, error) {
			return env.AppendTransport(ctx, out, word)
		})
	case Numeric:
		return appendBinaryNumeric(dst, v), nil
	case Bit, VarBit:
		return appendBinaryBits(dst, v), nil
	case Inet, Cidr:
		return appendBinaryNetwork(dst, v), nil
	case PgNDistinct, PgDependencies, PgMCVList:
		if !v.validStatistics() {
			return dst, fmt.Errorf("invalid statistics payload")
		}
		return append(dst, v.statisticsPayload().binary...), nil
	case PgNodeTree:
		text, err := d.OutputWithEnvironment(ctx, v, env)
		if err != nil {
			return dst, err
		}
		return env.AppendTransport(ctx, dst, text)
	case Void:
		return dst, nil
	}
	return dst, d.missingBinaryProvider(true)
}

// CheckBinaryInputDeclaration initializes only the declared receive function.
// Every domain has the generic domain receiver; its base provider is resolved
// when that receiver is actually invoked, including invocation on SQL NULL.
func (d *Descriptor) CheckBinaryInputDeclaration() error {
	if d == nil {
		return fmt.Errorf("invalid binary input type")
	}
	if d.IsDomain() {
		return nil
	}
	return d.unavailableBinaryProvider(false)
}

// CheckBinaryInput prepares receiver invocation, including domain base lookup,
// without converting a fabricated datum. NULL input must do this before domain
// checks, but must not execute nonnull record/node-tree or member conversion.
func (d *Descriptor) CheckBinaryInput() error {
	return d.checkBinaryProvider(false)
}

// CheckBinaryOutput initializes the declared send provider for result metadata
// already admitted by the planner. It does not admit values or grant codecs to
// lookup-only descriptors. Generic containers defer member providers to demand.
func (d *Descriptor) CheckBinaryOutput() error {
	return d.checkBinaryProvider(true)
}

func (d *Descriptor) checkBinaryProvider(output bool) error {
	if d == nil {
		direction := "input"
		if output {
			direction = "output"
		}
		return fmt.Errorf("invalid binary %s type", direction)
	}
	if d.IsDomain() {
		return d.Usage().BaseUsage().Type.checkBinaryProvider(output)
	}
	return d.unavailableBinaryProvider(output)
}

func (d *Descriptor) unavailableBinaryProvider(output bool) error {
	direction := "input"
	if output {
		direction = "output"
	}
	// The same actual codec boundary serves metadata initialization and the
	// binary receive/send dispatchers, not a second supported-type inventory.
	if d.id == ACLItem ||
		d.IsInstalledScalar() {
		return sqlstate.New("42883", fmt.Sprintf("no binary %s function available for type %s", direction, d.name))
	}
	if d.IsCatalogVector() || IsSnapshot(d.id) || d.id == Tid || d.id == Macaddr8 || d.IsBuiltinTextStorageCompanion() {
		return d.unsupportedBinaryProvider(output)
	}
	return nil
}

func (d *Descriptor) unsupportedBinaryProvider(output bool) error {
	direction := "input"
	if output {
		direction = "output"
	}
	return sqlstate.New("0A000", fmt.Sprintf("binary %s is not supported for type %s", direction, d.name))
}

func (d *Descriptor) missingBinaryProvider(output bool) error {
	if err := d.unavailableBinaryProvider(output); err != nil {
		return err
	}
	return d.unsupportedBinaryProvider(output)
}
