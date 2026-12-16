package sqltype

import (
	"context"

	"stuntgres/internal/sqlstate"
)

type installedInput func(d *Descriptor, ctx context.Context, text string, typmod int32, env InputEnvironment) (Value, error)
type installedOutput func(d *Descriptor, ctx context.Context, v Value, env OutputEnvironment) (string, error)
type installedLiteral uint8

const (
	literalQuoted installedLiteral = iota // '…' unescaped
	literalEscaped
)

type installedCodec struct {
	noIO       bool // GiST-only key: input/output return the refusal at the early position
	input      installedInput
	output     installedOutput
	literal    installedLiteral
	sqlLiteral func(d *Descriptor, v Value) (string, error)    // issn, issn13, upc only
	sameDatum  func(a, b Value) bool                           // nil: fall through
	datumSize  func(ctx context.Context, v Value) (int, error) // nil: fall through
	native     func(ctx context.Context, d *Descriptor, view nativeDatumView, state nativeDatumState) (Value, error)
	construct  func(id ID, name, declaration string) (*Descriptor, error) // nil for GiST storage key
	retag      func(same bool, from, to *Descriptor, v Value) error
}

var installedCodecs [installedKindCount]installedCodec

// init builds the table once to avoid an initialization cycle with constructors.
func init() {
	intbigIn, intbigOut := refusal("intbig_gkey")
	gtrgmIn, gtrgmOut := refusal("gtrgm")
	ghstoreIn, ghstoreOut := refusal("ghstore")
	ltreeGiSTIn, ltreeGiSTOut := refusal("ltree_gist")
	gistKeyIn, gistKeyOut := gistKeyRefusal()
	installedCodecs = [installedKindCount]installedCodec{
		installedQueryInt: {
			input:     textInput((*Descriptor).queryIntInput),
			output:    ctxOutput((*Descriptor).queryIntOutput),
			literal:   literalQuoted,
			sameDatum: sameQueryInt,
			datumSize: labelDatumSize,
			native:    nativeQueryInt,
			construct: QueryInt,
			retag:     retagQueryInt,
		},
		installedIntbigGkey: {
			noIO:      true,
			input:     intbigIn,
			output:    intbigOut,
			construct: IntbigGkey,
			retag:     retagIntbigGkey,
		},
		installedGtrgm: {
			noIO:      true,
			input:     gtrgmIn,
			output:    gtrgmOut,
			construct: Gtrgm,
			retag:     retagGtrgm,
		},
		installedGiSTStorageKey: {
			noIO:   true,
			input:  gistKeyIn,
			output: gistKeyOut,
			retag:  retagGiSTStorageKey,
		},
		installedGhstore: {
			noIO:      true,
			input:     ghstoreIn,
			output:    ghstoreOut,
			construct: Ghstore,
			retag:     retagGhstore,
		},
		installedLtreeGiST: {
			noIO:      true,
			input:     ltreeGiSTIn,
			output:    ltreeGiSTOut,
			construct: LtreeGiST,
			retag:     retagLtreeGiST,
		},
		installedSeg: {
			input:     textInput((*Descriptor).segInput),
			output:    ctxOutput((*Descriptor).segOutput),
			literal:   literalQuoted,
			sameDatum: sameSeg,
			native:    nativeSeg,
			construct: Seg,
			retag:     retagSeg,
		},
		installedLquery: {
			input:     textInput((*Descriptor).lqueryInput),
			output:    ctxOutput((*Descriptor).lqueryOutput),
			literal:   literalQuoted,
			sameDatum: sameLquery,
			datumSize: labelDatumSize,
			native:    nativeLquery,
			construct: Lquery,
			retag:     retagLquery,
		},
		installedLtree: {
			input:     textInput((*Descriptor).ltreeInput),
			output:    ctxOutput((*Descriptor).ltreeOutput),
			literal:   literalQuoted,
			sameDatum: sameLtree,
			datumSize: labelDatumSize,
			native:    nativeLtree,
			construct: Ltree,
			retag:     retagLtree,
		},
		installedLtxtquery: {
			input:     textInput((*Descriptor).ltxtqueryInput),
			output:    ctxOutput((*Descriptor).ltxtqueryOutput),
			literal:   literalQuoted,
			sameDatum: sameLtxtquery,
			datumSize: labelDatumSize,
			native:    nativeLtxtquery,
			construct: Ltxtquery,
			retag:     retagLtxtquery,
		},
		installedHstore: {
			input:     textInput((*Descriptor).hstoreInput),
			output:    ctxOutput((*Descriptor).hstoreOutput),
			literal:   literalEscaped,
			sameDatum: sameHstore,
			datumSize: fullDatumSize,
			native:    nativeHstore,
			construct: Hstore,
			retag:     retagHstore,
		},
		installedCube: {
			input:     textInput((*Descriptor).cubeInput),
			output:    (*Descriptor).cubeOutput,
			literal:   literalQuoted,
			sameDatum: sameCube,
			datumSize: fullDatumSize,
			native:    nativeCube,
			construct: Cube,
			retag:     retagCube,
		},
		installedCitext: {
			input: func(d *Descriptor, _ context.Context, text string, _ int32, _ InputEnvironment) (Value, error) {
				return Value{typ: d, text: text}, nil
			},
			output: func(_ *Descriptor, _ context.Context, v Value, _ OutputEnvironment) (string, error) {
				return v.text, nil
			},
			literal:   literalEscaped,
			sameDatum: sameCitext,
			datumSize: citextDatumSize,
			native:    nativeCitext,
			construct: Citext,
			retag:     retagCitext,
		},
		installedEAN13: {
			input:     isnInput((*Descriptor).ean13Input),
			output:    valueOutput((*Descriptor).ean13Output),
			literal:   literalQuoted,
			sameDatum: sameEan13,
			native:    nativeISN,
			construct: Ean13,
			retag:     retagEan13,
		},
		installedISBN: {
			input:     isnInput((*Descriptor).isbnInput),
			output:    valueOutput((*Descriptor).isbnOutput),
			literal:   literalQuoted,
			sameDatum: sameIsbn,
			native:    nativeISN,
			construct: Isbn,
			retag:     retagIsbn,
		},
		installedISBN13: {
			input:     isnInput((*Descriptor).isbnInput),
			output:    valueOutput((*Descriptor).isbn13Output),
			literal:   literalQuoted,
			sameDatum: sameIsbn13,
			native:    nativeISN,
			construct: Isbn13,
			retag:     retagIsbn13,
		},
		installedISMN: {
			input:     isnInput((*Descriptor).ismnInput),
			output:    valueOutput((*Descriptor).ismnOutput),
			literal:   literalQuoted,
			sameDatum: sameIsmn,
			native:    nativeISN,
			construct: Ismn,
			retag:     retagIsmn,
		},
		installedISMN13: {
			input:     isnInput((*Descriptor).ismnInput),
			output:    valueOutput((*Descriptor).ismn13Output),
			literal:   literalQuoted,
			sameDatum: sameIsmn13,
			native:    nativeISN,
			construct: Ismn13,
			retag:     retagIsmn13,
		},
		installedISSN: {
			input:      isnInput((*Descriptor).issnInput),
			output:     valueOutput((*Descriptor).issnOutput),
			sqlLiteral: (*Descriptor).issnSQLLiteral,
			sameDatum:  sameIssn,
			native:     nativeISN,
			construct:  Issn,
			retag:      retagIssn,
		},
		installedISSN13: {
			input:      isnInput((*Descriptor).issnInput),
			output:     valueOutput((*Descriptor).issn13Output),
			sqlLiteral: (*Descriptor).issnSQLLiteral,
			sameDatum:  sameIssn13,
			native:     nativeISN,
			construct:  Issn13,
			retag:      retagIssn13,
		},
		installedUPC: {
			input:      isnInput((*Descriptor).upcInput),
			output:     valueOutput((*Descriptor).upcOutput),
			sqlLiteral: (*Descriptor).upcSQLLiteral,
			sameDatum:  sameUpc,
			native:     nativeISN,
			construct:  Upc,
			retag:      retagUpc,
		},
		installedVector: {
			input:     typmodInput((*Descriptor).vectorInput),
			output:    ctxOutput((*Descriptor).vectorOutput),
			literal:   literalQuoted,
			sameDatum: sameVector,
			datumSize: vectorDatumSize,
			construct: Vector,
			retag:     retagVector,
		},
		installedHalfvec: {
			input:     typmodInput((*Descriptor).halfvecInput),
			output:    ctxOutput((*Descriptor).halfvecOutput),
			literal:   literalQuoted,
			sameDatum: sameHalfvec,
			datumSize: halfvecDatumSize,
			construct: Halfvec,
			retag:     retagHalfvec,
		},
		installedSparsevec: {
			input:     typmodInput((*Descriptor).sparsevecInput),
			output:    ctxOutput((*Descriptor).sparsevecOutput),
			literal:   literalQuoted,
			sameDatum: sameSparsevec,
			datumSize: sparsevecDatumSize,
			construct: Sparsevec,
			retag:     retagSparsevec,
		},
	}
}

// installedCodec returns the kind's table entry; nil when d has no installed kind.
func (d *Descriptor) installedCodec() *installedCodec {
	k := d.installedKind()
	if k == notInstalled {
		return nil
	}
	return &installedCodecs[k]
}

func textInput(f func(*Descriptor, context.Context, string) (Value, error)) installedInput {
	return func(d *Descriptor, ctx context.Context, text string, _ int32, _ InputEnvironment) (Value, error) {
		return f(d, ctx, text)
	}
}

func typmodInput(f func(*Descriptor, context.Context, string, int32) (Value, error)) installedInput {
	return func(d *Descriptor, ctx context.Context, text string, typmod int32, _ InputEnvironment) (Value, error) {
		return f(d, ctx, text, typmod)
	}
}

func isnInput(f func(*Descriptor, string, bool) (Value, error)) installedInput {
	return func(d *Descriptor, ctx context.Context, text string, _ int32, env InputEnvironment) (Value, error) {
		weak := env.IsnWeak
		if lifecycle, ok := env.DomainChecks.(ISNInputLifecycle); ok {
			var err error
			weak, err = lifecycle.PrepareIsnInput(ctx, d)
			if err != nil {
				return Value{}, err
			}
		}
		return f(d, text, weak)
	}
}

func ctxOutput(f func(*Descriptor, context.Context, Value) (string, error)) installedOutput {
	return func(d *Descriptor, ctx context.Context, v Value, _ OutputEnvironment) (string, error) {
		return f(d, ctx, v)
	}
}

func valueOutput(f func(*Descriptor, Value) (string, error)) installedOutput {
	return func(d *Descriptor, _ context.Context, v Value, _ OutputEnvironment) (string, error) {
		return f(d, v)
	}
}

func refusal(name string) (installedInput, installedOutput) {
	return func(*Descriptor, context.Context, string, int32, InputEnvironment) (Value, error) {
			return Value{}, sqlstate.New("0A000", "cannot accept a value of type "+name)
		}, func(*Descriptor, context.Context, Value, OutputEnvironment) (string, error) {
			return "", sqlstate.New("0A000", "cannot display a value of type "+name)
		}
}

func gistKeyRefusal() (installedInput, installedOutput) {
	return func(d *Descriptor, _ context.Context, _ string, _ int32, env InputEnvironment) (Value, error) {
			return Value{}, d.gistStorageKeyInputError(env)
		}, func(*Descriptor, context.Context, Value, OutputEnvironment) (string, error) {
			return "", gistStorageKeyOutputError()
		}
}
