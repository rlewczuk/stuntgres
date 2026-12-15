package pgcatalog

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/sqltype"
)

// Projection positions are the released pg_proc attribute numbers minus one.
// Both descriptor and metadata-only producers use this single layout.
const (
	procOID = iota
	procName
	procNamespace
	procOwner
	procLanguage
	procCost
	procRows
	procVariadic
	procSupport
	procKind
	procSecurityDefiner
	procLeakproof
	procStrict
	procReturnsSet
	procVolatility
	procParallel
	procNArgs
	procNDefaults
	procResult
	procArgTypes
	procAllArgTypes
	procArgModes
	procArgNames
	procArgDefaults
	procTransformTypes
	procSource
	procBinary
	procSQLBody
	procConfig
	procACL
	procedureColumnCount
)

var procedureColumnTypes = [procedureColumnCount]sqltype.ID{
	sqltype.Oid, sqltype.Name, sqltype.Oid, sqltype.Oid, sqltype.Oid,
	sqltype.Float4, sqltype.Float4, sqltype.Oid, sqltype.Regproc, sqltype.Char,
	sqltype.Bool, sqltype.Bool, sqltype.Bool, sqltype.Bool, sqltype.Char,
	sqltype.Char, sqltype.Int2, sqltype.Int2, sqltype.Oid, sqltype.OidVector,
	1028, 1002, 1009, sqltype.PgNodeTree, 1028, sqltype.Text, sqltype.Text,
	sqltype.PgNodeTree, 1009, 1034,
}

func fillProcedureRow(row []sqltype.Value, nullRow *[procedureColumnCount]sqltype.Value, in Input, d *catalog.Procedure, argVectors map[catalog.ProcedureSignature]sqltype.Value) error {
	ctx, view, source := in.Context, in.Catalog, in.Source
	if !d.Display.Valid() {
		return fmt.Errorf("stuntgres: invalid routine declaration display")
	}
	copy(row, nullRow[:])
	var valueErr error
	integer := func(i int, n int64) {
		var err error
		if source.Columns[i].Usage.Type.ID() == sqltype.Oid {
			row[i], err = sqltype.OIDValue(source.Columns[i].Usage.Type, uint32(n))
		} else {
			row[i], err = sqltype.Integer(source.Columns[i].Usage.Type, n)
		}
		if err != nil {
			valueErr = err
		}
	}
	text := func(i int, s string) { row[i] = sqltype.String(source.Columns[i].Usage.Type, s) }
	boolean := func(i int, b bool) { row[i] = sqltype.Boolean(source.Columns[i].Usage.Type, b) }
	floating := func(i int, n float64) {
		var err error
		row[i], err = sqltype.Float(source.Columns[i].Usage.Type, n)
		if err != nil {
			valueErr = err
		}
	}
	integer(procOID, int64(d.Address().ObjectID))
	text(procName, d.Name())
	integer(procNamespace, int64(d.Namespace().ObjectID))
	integer(procOwner, int64(d.Owner.ID()))
	integer(procNArgs, ProcedureArity(d))
	integer(procResult, int64(d.Result))
	languageAddress, languageErr := catalog.ProcedureLanguageAddress(view, d)
	if languageErr != nil {
		return languageErr
	}
	integer(procLanguage, int64(languageAddress.ObjectID))
	vol := "v"
	if d.Volatility == expr.Stable {
		vol = "s"
	} else if d.Volatility == expr.Immutable {
		vol = "i"
	}
	text(procVolatility, vol)
	boolean(procStrict, d.Strict)
	parallel := "s"
	if d.Foreign != nil {
		parallel = "u"
	} else if d.Aggregate != nil && d.DynamicCallable() {
		parallel = "u"
		if d.Aggregate.Parallel == 's' || d.Aggregate.Parallel == 'r' {
			parallel = asciiByteString(d.Aggregate.Parallel)
		}
	} else if d.Builtin != nil {
		switch d.Builtin.Parallel {
		case 'r':
			parallel = "r"
		case 'u':
			parallel = "u"
		}
	}
	if d.Installed.Parallel != 0 {
		parallel = asciiByteString(d.Installed.Parallel)
	}
	if d.Parallel != 0 {
		parallel = asciiByteString(d.Parallel)
	}
	text(procParallel, parallel)
	text(procKind, asciiByteString(byte(d.RoutineKind)))
	text(procSource, d.Display.Source)
	if d.Display.HasBinary {
		text(procBinary, d.Display.Binary)
	}
	var err error
	row[procSupport], err = sqltype.RegprocValue(source.Columns[procSupport].Usage.Type, uint32(d.Display.Support))
	if err != nil {
		return err
	}
	boolean(procLeakproof, d.Display.Leakproof)
	variadic, err := ProcedureVariadic(d)
	if err != nil {
		return err
	}
	if argVectors != nil {
		if cached, ok := argVectors[d.Signature]; ok {
			if err := ctx.Err(); err != nil {
				return err
			}
			row[procArgTypes] = cached
		} else {
			row[procArgTypes], err = procedureArgumentVector(ctx, source.Columns[procArgTypes].Usage.Type, d.Signature)
			if err != nil {
				return err
			}
			argVectors[d.Signature] = row[procArgTypes]
		}
	} else {
		row[procArgTypes], err = procedureArgumentVector(ctx, source.Columns[procArgTypes].Usage.Type, d.Signature)
		if err != nil {
			return err
		}
	}
	row[procAllArgTypes], row[procArgModes], err = procedureFormalArrays(
		ctx,
		d,
		source.Columns[procAllArgTypes].Usage.Type,
		source.Columns[procArgModes].Usage.Type,
		variadic,
		row[procArgTypes],
	)
	if err != nil {
		return err
	}
	names, err := ProcedureNameProjection(view, d)
	if err != nil {
		return err
	}
	if names.present {
		elements := make([]sqltype.Value, names.count)
		for i := range elements {
			elements[i] = sqltype.String(source.Columns[procArgNames].Usage.Type.Element(), names.At(i))
		}
		row[procArgNames], err = sqltype.OwnedArrayValue(
			source.Columns[procArgNames].Usage.Type,
			[]sqltype.ArrayDimension{{Lower: 1, Length: int32(len(elements))}},
			elements,
		)
		if err != nil {
			return err
		}
	}
	if installation, ok := catalog.OriginInstallation(d); ok &&
		d.Implementation != nil &&
		(installation.Provider == "pgrowlocks" ||
			installation.Provider == "intagg" && d.RoutineKind == catalog.FunctionRoutine && d.Signature == "1007" && d.Result == 23) {
		if err := validateInstalledProcedureOwner(view, d); err != nil {
			return err
		}
	}
	boolean(procReturnsSet, d.ReturnsSet())
	floating(procRows, float64(d.RowEstimate()))
	integer(procVariadic, int64(variadic))
	integer(procNDefaults, procedureDefaultCount(d))
	row[procArgDefaults], row[procSQLBody], err = in.Runtime.RoutineTrees(ctx, view, d, source.Columns[procArgDefaults].Usage.Type)
	if err != nil {
		return err
	}
	if d.Display.TransformTypes.Len() != 0 {
		elements := make([]sqltype.Value, d.Display.TransformTypes.Len())
		for i := range elements {
			id := d.Display.TransformTypes.At(i)
			if _, ok := view.LookupType(sqltype.ID(id)); !ok {
				return fmt.Errorf("stuntgres: missing routine transform type")
			}
			elements[i], err = sqltype.OIDValue(source.Columns[procTransformTypes].Usage.Type.Element(), uint32(id))
			if err != nil {
				return err
			}
		}
		row[procTransformTypes], err = sqltype.OwnedArrayValue(
			source.Columns[procTransformTypes].Usage.Type,
			[]sqltype.ArrayDimension{{Lower: 1, Length: int32(len(elements))}},
			elements,
		)
		if err != nil {
			return err
		}
	}
	floating(procCost, float64(d.CostEstimate()))
	boolean(procSecurityDefiner, d.SecurityDefiner)
	if d.Configuration.Len() != 0 {
		elements := make([]sqltype.Value, d.Configuration.Len())
		for i := range elements {
			elements[i] = sqltype.String(source.Columns[procConfig].Usage.Type.Element(), d.Configuration.At(i))
		}
		row[procConfig], err = sqltype.OwnedArrayValue(
			source.Columns[procConfig].Usage.Type,
			[]sqltype.ArrayDimension{{Lower: 1, Length: int32(len(elements))}},
			elements,
		)
		if err != nil {
			return err
		}
	}
	acl, err := in.Runtime.ObjectACL(view, d.Address())
	if err != nil {
		return err
	}
	row[procACL], err = ClassACL(in.CatalogOwner, in.Roles, source.Columns[procACL].Usage.Type, acl)
	if err != nil {
		return err
	}
	if valueErr != nil {
		return valueErr
	}
	return nil
}
