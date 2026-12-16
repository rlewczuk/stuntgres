package sqltype

import (
	"context"
	"fmt"
	"math"
)

// datumRepresentation is immutable physical provenance, not a storage policy.
// Zero means a freshly constructed flat datum. Ordinary scalar copies need no
// allocation; only a native image decoder can establish compression provenance.
type datumRepresentation struct {
	size   int32
	form   uint8
	replay bool // destination-validated inline form awaits its one publication
}

const (
	datumShort uint8 = iota + 1
	datumLong
	datumPGLZ
	datumLZ4
)

// DatumSize reports PostgreSQL's actual datum size, including the actual outer
// header. It is neither a wire size nor a Go allocation size. NULL belongs to
// the caller's strict SQL function contract.
func DatumSize(ctx context.Context, v Value) (int32, error) {
	if ctx == nil {
		return 0, fmt.Errorf("stuntgres: missing datum measurement context")
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if v.typ == nil || v.null {
		return 0, fmt.Errorf("stuntgres: invalid datum measurement")
	}
	if v.representation.form != 0 {
		if v.typ.PostgreSQLTypeLength() != -1 || v.representation.size <= 0 {
			return 0, nativeLayoutError()
		}
		return v.representation.size, nil
	}
	n, err := flatDatumSize(ctx, v)
	if err != nil {
		return 0, err
	}
	if n < 0 || n > math.MaxInt32 {
		return 0, fmt.Errorf("stuntgres: datum too large")
	}
	return int32(n), nil
}

// DatumCompression returns an algorithm only for a decoded compressed image.
func (v Value) DatumCompression() string {
	switch v.representation.form {
	case datumPGLZ:
		return "pglz"
	case datumLZ4:
		return "lz4"
	}
	return ""
}

// DatumToastChunkID is absent: none of the admitted native producers creates
// an on-disk external datum. A compression decoder does not establish one.
func (v Value) DatumToastChunkID() (uint32, bool) { return 0, false }

// PreserveRepresentation carries an immutable physical representation across a
// layout-preserving generation or identity reown (such as Restore's descriptor
// or role-OID remapping) without fabricating provenance.
func (v Value) PreserveRepresentation(source Value) Value {
	if v.typ == nil || v.null || v.representation.form != 0 || source.representation.form == 0 || v.typ.PostgreSQLTypeLength() != -1 {
		return v
	}
	v.representation = source.representation
	return v
}

// PackDatum is heap formation's inline packing operation. Policy is captured by
// the materialization owner before publication, never read by an inspector.
// Existing short/compressed representations are preserved even under PLAIN.
func PackDatum(ctx context.Context, v Value, storage string) (Value, error) {
	if err := ctx.Err(); err != nil {
		return Value{}, err
	}
	if v.typ == nil {
		return Value{}, fmt.Errorf("stuntgres: invalid materialized datum")
	}
	if v.null || v.typ.PostgreSQLTypeLength() != -1 || v.representation.replay || v.representation.form != 0 && v.representation.form != datumLong || storage == "p" {
		return v, nil
	}
	n, err := DatumSize(ctx, v)
	if err != nil {
		return Value{}, err
	}
	if n <= 130 {
		v.representation = datumRepresentation{size: n - 3, form: datumShort}
	}
	return v, nil
}

func datumAlignment(d *Descriptor) int {
	switch d.AttributeFacts().Alignment {
	case "s":
		return 2
	case "i":
		return 4
	case "d":
		return 8
	}
	return 1
}
func datumAlign(n, alignment int) int { return (n + alignment - 1) & -alignment }

func citextDatumSize(_ context.Context, v Value) (int, error) {
	return 4 + len(v.text), nil
}
func fullDatumSize(ctx context.Context, v Value) (int, error) {
	w := nativeDatumWriter{ctx: ctx}
	err := w.fullDatum(v)
	return w.at, err
}
func vectorDatumSize(_ context.Context, v Value) (int, error) {
	if !v.validVector() {
		return 0, nativeLayoutError()
	}
	return 8 + 4*len(v.vectorPayload().Elements), nil
}
func halfvecDatumSize(_ context.Context, v Value) (int, error) {
	if !v.validHalfvec() {
		return 0, nativeLayoutError()
	}
	return 8 + 2*len(v.halfvecPayload().Elements), nil
}
func sparsevecDatumSize(_ context.Context, v Value) (int, error) {
	if !v.validSparsevec() {
		return 0, nativeLayoutError()
	}
	return 16 + 8*len(v.sparsevecPayload().Indices), nil
}

func flatDatumSize(ctx context.Context, v Value) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	d := v.typ.BaseType()
	if n := d.PostgreSQLTypeLength(); n >= 0 {
		return int(n), nil
	} else if n == -2 {
		return len(v.text) + 1, nil
	}
	if d.IsComposite() {
		return compositeDatumSize(ctx, v)
	}
	if d.IsCatalogVector() {
		return catalogVectorDatumSize(ctx, v)
	}
	if d.IsArray() || v.statisticArrayPayload() != nil {
		return arrayDatumSize(ctx, v)
	}
	if d.IsRange() {
		return rangeDatumSize(ctx, d, v.rangeDatum, 8, true)
	}
	if d.IsMultirange() {
		return multirangeDatumSize(ctx, v)
	}
	if c := d.installedCodec(); c != nil && c.datumSize != nil {
		return c.datumSize(ctx, v)
	}
	switch d.id {
	case Text, VarChar, BPChar, Bytea, JSON, Refcursor:
		return 4 + len(v.text), nil
	case XML:
		if v.xmlPayload() == nil {
			return 0, nativeLayoutError()
		}
		return 4 + len(v.xmlPayload().result.Original()), nil
	case Bit, VarBit:
		return 8 + (len(v.text)+7)/8, nil
	case Path:
		if v.pathPayload() == nil {
			return 0, nativeLayoutError()
		}
		return 16 + 16*len(v.pathPayload().points), nil
	case Polygon:
		if v.polygonPayload() == nil {
			return 0, nativeLayoutError()
		}
		return 40 + 16*len(v.polygonPayload().points), nil
	case PgSnapshot, TxidSnapshot:
		if v.snapshotPayload() == nil {
			return 0, nativeLayoutError()
		}
		return 24 + 8*len(v.snapshotPayload().members), nil
	case PgNDistinct, PgDependencies, PgMCVList:
		if v.statisticsPayload() == nil {
			return 0, nativeLayoutError()
		}
		return 4 + len(v.statisticsPayload().binary), nil
	case PgNodeTree:
		n, err := v.NodeTreePayloadSize(ctx)
		if err != nil {
			return 0, err
		}
		if n > math.MaxInt32-4 {
			return 0, fmt.Errorf("stuntgres: datum too large")
		}
		return int(4 + n), nil
	case TSVector:
		return v.ftsVectorPayload().DatumSize(ctx)
	case TSQuery:
		return v.ftsQueryPayload().DatumSize(ctx)
	case JSONPath:
		if v.jsonpathPayload() == nil {
			return 0, nativeLayoutError()
		}
		return jsonpathDatumSize(ctx, v.jsonpathPayload().root, 8)
	case Numeric, Inet, Cidr, JSONB:
		w := nativeDatumWriter{ctx: ctx}
		err := w.fullDatum(v)
		return w.at, err
	}
	return 0, fmt.Errorf("stuntgres: invalid datum layout for %s", d.DiagnosticName())
}
