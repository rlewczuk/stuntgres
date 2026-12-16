package extension

import (
	"fmt"
	"slices"
	"strconv"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// VectorProvider installs the released vector 0.8.7 scalar types.
type VectorProvider struct{ control catalog.ExtensionControl }

func (*VectorProvider) checkTypeOrigin(in typeOriginInput) (typeOriginCheck, error) {
	accepted := false
	for _, recipe := range vectorRecipes {
		if in.slot == recipe.slot {
			accepted = recipe.accept(in.t.SQLType)
		}
	}
	if accepted {
		return typeOriginAccepted, nil
	}
	return typeOriginRejected, nil
}

func (p *VectorProvider) usesInstalledTypes(*catalog.Procedure) bool { return p != nil }

// Control implements catalog.ExtensionImplementation.
func (p *VectorProvider) Control() catalog.ExtensionControl { return p.control.Detached() }
func (p *VectorProvider) Versions() catalog.ExtensionVersions {
	return catalog.ExtensionVersions{Bases: []string{"0.8.7"}}
}

var StockVector = &VectorProvider{control: catalog.ExtensionControl{Version: "0.8.7", Superuser: true, Relocatable: true, Comment: new("vector data type and ivfflat and hnsw access methods")}}

const (
	vectorTypeSlot = iota
	vectorInputSlot
	vectorOutputSlot
	halfvecTypeSlot
	halfvecInputSlot
	halfvecOutputSlot
	sparsevecTypeSlot
	sparsevecInputSlot
	sparsevecOutputSlot
	VectorMemberCount
)

// Exported declaration slots for provider tests and callers of the recipe.
func VectorTypeSlot() int   { return vectorTypeSlot }
func VectorInputSlot() int  { return vectorInputSlot }
func VectorOutputSlot() int { return vectorOutputSlot }

// vectorRecipe is one released type/input/output triple. Array companions are
// generated from the base type, never listed in the installation recipe.
var vectorRecipes = [...]struct {
	slot          int
	name          string
	constructor   func(sqltype.ID, string, string) (*sqltype.Descriptor, error)
	accept        func(*sqltype.Descriptor) bool
	typeContext   string
	inputContext  string
	outputContext string
}{
	{
		slot: vectorTypeSlot, name: "vector", constructor: sqltype.Vector, accept: (*sqltype.Descriptor).IsVector,
		typeContext:   "SQL statement \"CREATE TYPE vector (\n\tINPUT     = vector_in,\n\tOUTPUT    = vector_out,\n\tTYPMOD_IN = vector_typmod_in,\n\tRECEIVE   = vector_recv,\n\tSEND      = vector_send,\n\tSTORAGE   = external\n)\"\nextension script file \"vector--0.8.7.sql\", near line 33",
		inputContext:  vectorCodecContext("vector_in", false),
		outputContext: vectorCodecContext("vector_out", true),
	},
	{
		slot: halfvecTypeSlot, name: "halfvec", constructor: sqltype.Halfvec, accept: (*sqltype.Descriptor).IsHalfvec,
		typeContext:   "SQL statement \"CREATE TYPE halfvec (\n\tINPUT     = halfvec_in,\n\tOUTPUT    = halfvec_out,\n\tTYPMOD_IN = halfvec_typmod_in,\n\tRECEIVE   = halfvec_recv,\n\tSEND      = halfvec_send,\n\tSTORAGE   = external\n)\"\nextension script file \"vector--0.8.7.sql\", near line 477",
		inputContext:  vectorCodecContext("halfvec_in", false),
		outputContext: vectorCodecContext("halfvec_out", true),
	},
	{
		slot: sparsevecTypeSlot, name: "sparsevec", constructor: sqltype.Sparsevec, accept: (*sqltype.Descriptor).IsSparsevec,
		typeContext:   "SQL statement \"CREATE TYPE sparsevec (\n\tINPUT     = sparsevec_in,\n\tOUTPUT    = sparsevec_out,\n\tTYPMOD_IN = sparsevec_typmod_in,\n\tRECEIVE   = sparsevec_recv,\n\tSEND      = sparsevec_send,\n\tSTORAGE   = external\n)\"\nextension script file \"vector--0.8.7.sql\", near line 942",
		inputContext:  vectorCodecContext("sparsevec_in", false),
		outputContext: vectorCodecContext("sparsevec_out", true),
	},
}

func vectorCodecContext(name string, output bool) string {
	signature, result := "cstring", name
	if output {
		signature, result = name, "cstring"
	}
	return "SQL statement \"CREATE FUNCTION " + name + "(" + signature + ")\nRETURNS " + result + "\nAS '$libdir/vector'\nLANGUAGE C STRICT IMMUTABLE PARALLEL SAFE\"\nextension script file \"vector--0.8.7.sql\""
}

// VectorSignature is the decimal argument signature used by installed routines.
func VectorSignature(id sqltype.ID) catalog.ProcedureSignature {
	return catalog.ProcedureSignature(strconv.FormatUint(uint64(id), 10))
}

func (p *VectorProvider) validateRecipe(v catalog.Read, ext *catalog.Extension) error {
	invalid := func() error { return fmt.Errorf("stuntgres: invalid vector manifest") }
	if !currentManifest(v, ext) ||
		p != StockVector ||
		ext.Name() != "vector" ||
		ext.Version != p.control.Version ||
		len(ext.Installation.Members) != VectorMemberCount ||
		!slices.Equal(ext.Members, ext.Installation.Members) {
		return invalid()
	}
	for _, recipe := range vectorRecipes {
		slot := recipe.slot
		if ext.Installation.Members[slot].ClassID != ids.TypeClassID ||
			ext.Installation.Members[slot+1].ClassID != ids.ProcedureClassID ||
			ext.Installation.Members[slot+2].ClassID != ids.ProcedureClassID {
			return invalid()
		}
		base, ok := v.Type(ext.Installation.Members[slot])
		if !ok ||
			base.SQLType == nil ||
			!recipe.accept(base.SQLType) ||
			base.Address() != ext.Installation.Members[slot] ||
			base.Extension != ext.Address() ||
			base.ObjectRevision == 0 ||
			base.Array == 0 {
			return invalid()
		}
		if err := ValidateProviderHeader(v, base, ids.TypeClassID); err != nil {
			return err
		}
		array, ok := v.Type(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(base.Array)})
		if !ok ||
			array.SQLType == nil ||
			!array.SQLType.IsArray() ||
			!array.SQLType.Concrete() ||
			array.SQLType.Element() != base.SQLType ||
			array.Namespace() != base.Namespace() ||
			array.Owner != base.Owner ||
			array.Extension != (ids.ObjectAddress{}) {
			return invalid()
		}
		if err := validateRegisteredType(v, array); err != nil {
			return err
		}
		for _, address := range ext.Installation.Members[slot+1 : slot+3] {
			proc, ok := v.Procedure(address)
			if !ok {
				return invalid()
			}
			if _, err := ProcedureSymbol(v, proc); err != nil {
				return err
			}
		}
	}
	return nil
}

func (p *VectorProvider) ValidateExtension(v catalog.Read, ext *catalog.Extension) error {
	return ValidateCurrentInstallation(v, ext, p)
}

func (p *VectorProvider) ValidateProcedure(v catalog.Read, proc *catalog.Procedure) error {
	return ValidateProcedureOrigin(v, proc, p)
}
