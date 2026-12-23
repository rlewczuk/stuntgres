package analyze

import (
	"strconv"
	"strings"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/proc"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func SQLCallableShape(view catalog.Read, reader catalog.DefinitionReader, d *catalog.Procedure, raw parser.FunctionExpr) (SQLCallable, bool) {
	if d.RoutineDefinition() != nil {
		return sqlRoutineParameterShape(view, reader, d, raw)
	}
	candidate := SQLCallable{Procedure: d}
	var declared []sqltype.Usage
	if d.Signature != "" {
		for part := range strings.SplitSeq(string(d.Signature), ",") {
			id, err := strconv.ParseUint(part, 10, 32)
			t, ok := catalog.DefinitionTypeAt(view, reader, sqltype.ID(id))
			if err != nil || !ok {
				return candidate, false
			}
			declared = append(declared, t.Usage())
			candidate.polymorphic = candidate.polymorphic || !t.Concrete()
		}
	}
	if outputs := d.OutputDeclaration(); raw.ProcedureCall && outputs != nil {
		layout := &proc.Definition{
			Inputs:       declared,
			InputFormals: make([]int, len(declared)),
			FormalInputs: make([]int, len(declared)+outputs.Len()),
			Formals:      make([]proc.Formal, len(declared)+outputs.Len()),
		}
		defaults := int(d.Installed.Defaults)
		variadic := sqltype.ID(0)
		if d.Builtin != nil {
			defaults, variadic = int(d.Builtin.Defaults), sqltype.ID(d.Builtin.Variadic)
		}
		for i, usage := range declared {
			layout.InputFormals[i], layout.FormalInputs[i] = i, i
			layout.Formals[i] = proc.Formal{Mode: "i", Name: outputs.Name(i), Usage: usage}
			layout.Formals[i].HasDefault = i >= len(declared)-defaults
			if i == len(declared)-1 && variadic != 0 {
				layout.Formals[i].Mode = "v"
			}
		}
		for i := range outputs.Len() {
			t, ok := catalog.DefinitionTypeAt(view, reader, sqltype.ID(outputs.Type(i)))
			if !ok {
				return candidate, false
			}
			index := len(declared) + i
			layout.FormalInputs[index] = -1
			layout.Formals[index] = proc.Formal{Mode: "o", Name: outputs.Name(index), Usage: t.Usage()}
		}
		projected := *d
		projected.SQL = layout
		candidate, valid := sqlRoutineParameterShape(view, reader, &projected, raw)
		candidate.Procedure = d
		return candidate, valid
	}
	if len(raw.ArgNames) > 0 {
		if len(declared) == 0 {
			return candidate, false
		}
		if d.Installed.ArgumentNames[0] != "" {
			candidate.NamedDeclaration = declared
			return candidate, true
		}
		binding, err := callableProviderBindingName(view, d)
		if err != nil {
			return candidate, false
		}
		family, ok := functions.Lookup(binding)
		if !ok || family.NamedCall == nil {
			return candidate, false
		}
		candidate.NamedDeclaration = declared
		return candidate, true
	}
	defaults := int(d.Installed.Defaults)
	variadic := sqltype.ID(0)
	if d.Builtin != nil {
		defaults = int(d.Builtin.Defaults)
		variadic = sqltype.ID(d.Builtin.Variadic)
	}
	if d.Aggregate != nil && d.Aggregate.Variadic {
		variadic = sqltype.Any
	}
	if d.RangeConstructor != nil {
		variadic = sqltype.ID(d.RangeConstructor.Variadic())
	}
	n := len(raw.Args)
	if raw.Variadic {
		fixedInquiry := false
		if variadic == 0 && d.Builtin != nil && d.Builtin.Providers&functions.CatalogRoutineProvider != 0 {
			switch d.Builtin.Identity.ID {
			case 1081, 1349, 1619, 6315:
				fixedInquiry = true
			}
		}
		// PostgreSQL ignores the marker on this nonvariadic scalar once selected.
		fixedHashtext := variadic == 0 && d.Builtin != nil &&
			d.Builtin.Identity.ID == 400 && d.Builtin.Providers&functions.IndexSupportRoutineProvider != 0
		// The same holds for jsonb_delete(jsonb,text) and (jsonb,integer).
		fixedDelete := variadic == 0 && d.Builtin != nil &&
			(d.Builtin.Identity.ID == 3302 || d.Builtin.Identity.ID == 3303)
		if variadic == 0 && !fixedInquiry && !fixedHashtext && !fixedDelete || n != len(declared) {
			return candidate, false
		}
		candidate.Inputs = declared
		// The catalog inquiries still require the winning family's pure probe.
		candidate.polymorphic = candidate.polymorphic || fixedInquiry
		return candidate, true
	}
	if variadic != 0 {
		fixed := len(declared) - 1
		if n < fixed {
			return candidate, false
		}
		element, ok := catalog.DefinitionTypeAt(view, reader, variadic)
		if !ok {
			return candidate, false
		}
		candidate.Inputs = make([]sqltype.Usage, n)
		copy(candidate.Inputs, declared[:fixed])
		for i := fixed; i < n; i++ {
			candidate.Inputs[i] = element.Usage()
		}
		candidate.Variadic = true
		return candidate, true
	}
	if n > len(declared) || n < len(declared)-defaults {
		return candidate, false
	}
	candidate.Inputs = declared[:n]
	return candidate, true
}

// Expanded signatures mask only identical supplied-input shapes. Within one
// namespace a nonvariadic declaration wins over a variadic expansion; distinct
// defaultable declarations with the same supplied inputs remain ambiguous.
func AppendSQLCallable(candidates []SQLCallable, candidate SQLCallable) []SQLCallable {
	for i, old := range candidates {
		if len(old.Inputs) != len(candidate.Inputs) {
			continue
		}
		same := true
		for j := range old.Inputs {
			if old.Inputs[j].Type != candidate.Inputs[j].Type {
				same = false
				break
			}
		}
		if !same {
			continue
		}
		if old.Path != candidate.Path {
			return candidates
		}
		if old.Variadic != candidate.Variadic {
			if old.Variadic {
				candidates[i] = candidate
			}
			return candidates
		}
	}
	return append(candidates, candidate)
}

func (b *Binder) ProbeSQLCallable(raw parser.FunctionExpr, operands []functions.Argument, candidate *SQLCallable) bool {
	if candidate.Procedure.RoutineDefinition() != nil {
		return b.probeRoutineSignature(operands, candidate)
	}
	if candidate.Procedure.Result == 2281 {
		return b.probeRoutineSignature(operands, candidate)
	}
	for _, input := range candidate.Inputs {
		if input.Type.ID() == sqltype.Internal {
			return b.probeRoutineSignature(operands, candidate)
		}
	}
	if candidate.Procedure.Aggregate != nil && candidate.Procedure.Aggregate.Variadic {
		candidate.Targets = append([]sqltype.Usage(nil), candidate.Inputs...)
		for i, operand := range operands {
			if candidate.Inputs[i].Type.ID() == sqltype.Any {
				candidate.Targets[i] = operand.Usage
				if candidate.Targets[i].Type == nil {
					candidate.Targets[i] = b.Type(sqltype.Text).Usage()
				}
			}
		}
		return true
	}
	if candidate.Procedure.Installed.ArgumentNames[0] != "" {
		declared := candidate.Inputs
		if candidate.NamedDeclaration != nil {
			declared = candidate.NamedDeclaration
		}
		if len(declared) > 4 || raw.Variadic {
			return false
		}
		if len(operands) == len(declared) {
			// Complete installed calls belong to their actual declaration,
			// not an ordinary family sharing the same binding spelling.
			var names [7]string
			copy(names[:], candidate.Procedure.Installed.ArgumentNames[:])
			written, _, valid := functions.RegexpSlots(raw, names, len(operands))
			if !valid {
				return false
			}
			candidate.Inputs = make([]sqltype.Usage, len(declared))
			candidate.Targets = make([]sqltype.Usage, len(declared))
			for i, slot := range written[:len(operands)] {
				target := declared[slot]
				if operands[i].Usage.Type != nil && !b.CanCoerce(operands[i].Usage, target, sqltype.Implicit) {
					return false
				}
				candidate.Inputs[i], candidate.Targets[i] = target, target
			}
			return true
		}
		defaults := int(candidate.Procedure.Installed.Defaults)
		if candidate.NamedDeclaration == nil || defaults > len(declared) || len(operands) > len(declared) || len(operands) < len(declared)-defaults {
			return false
		}
	}
	if candidate.NamedDeclaration != nil {
		binding, err := callableProviderBindingName(b.BindingCatalog(), candidate.Procedure)
		if err != nil {
			return false
		}
		family, ok := functions.Lookup(binding)
		if !ok || family.NamedCall == nil {
			return false
		}
		// Installed omissions need a default-aware family shape; declarations
		// without catalog names retain their named hook. Rejection is final.
		raw = providerFunctionSyntax(raw, binding)
		var valid bool
		candidate.Inputs, candidate.Targets, valid = family.NamedCall(b, raw, operands, candidate.NamedDeclaration)
		return valid
	}
	// Concrete formals admit catalog edges before a polymorphic family's shape
	// probe. Probe sees the selected formal usage, but ranking retains the
	// original operands and declarations. No expression is constructed here.
	var small [8]functions.Argument
	probe := small[:min(len(operands), len(small))]
	if len(operands) > len(small) {
		probe = make([]functions.Argument, len(operands))
	}
	copy(probe, operands)
	for i, formal := range candidate.Inputs {
		if formal.Type != nil && formal.Type.Concrete() && probe[i].Usage.Type != nil {
			if !b.CanCoerce(probe[i].Usage, formal, sqltype.Implicit) {
				return false
			}
			probe[i].Usage = formal
		}
	}
	operands = probe
	name, err := callableProviderBindingName(b.BindingCatalog(), candidate.Procedure)
	if err != nil {
		return false
	}
	// The installed scalar comparator is engine-owned, not a registry
	// function family. Its authenticated ANYENUM declaration uses the same
	// concrete-generation resolver as ordinary polymorphic signatures.
	if candidate.Procedure.Implementation == extension.StockBtreeGin && name == "gin_enum_cmp" {
		return b.probeRoutineSignature(operands, candidate)
	}
	if name == "hstore_from_record" || name == "hstore_populate_record" {
		return b.probeRoutineSignature(operands, candidate)
	}
	raw = providerFunctionSyntax(raw, name)
	if candidate.Procedure.RoutineKind == catalog.WindowRoutine {
		if family, ok := functions.LookupWindowFunction(name); ok && family.ProbeCall != nil {
			return family.ProbeCall(b, raw, operands, candidate.Inputs, candidate.Targets)
		}
	} else if candidate.Procedure.RoutineKind == catalog.AggregateRoutine {
		if family, ok := functions.LookupAggregate(name); ok && family.ProbeCall != nil {
			return family.ProbeCall(b, raw, operands, candidate.Inputs, candidate.Targets)
		}
	} else if family, ok := functions.Lookup(name); ok && family.ProbeCall != nil {
		return family.ProbeCall(b, raw, operands, candidate.Inputs, candidate.Targets)
	}
	return probeLegacySQLCallable(raw, operands, candidate.Inputs, candidate.Targets)
}

// These families remain engine-owned in the existing dispatch chain.
func probeLegacySQLCallable(raw parser.FunctionExpr, operands []functions.Argument, declared, targets []sqltype.Usage) bool {
	name := raw.Name.Parts[len(raw.Name.Parts)-1].Text
	switch name {
	case "enum_first", "enum_last", "enum_range":
		selection, resolution := functions.ResolveEnum(name, true, operands)
		if resolution != functions.Resolved {
			// Unknown enum inputs remain candidates until the winning family
			// produces its established polymorphic diagnostic.
			for _, o := range operands {
				if o.Usage.Type != nil {
					return false
				}
			}
			for i := range targets {
				targets[i] = sqltype.Usage{}
			}
			return true
		}
		for i := range targets {
			targets[i] = selection.Descriptor.Usage()
		}
		return true
	case "generate_subscripts":
		var ok bool
		targets[0], ok = subscriptInputTarget(operands[0].Usage.Type)
		return ok
	case "unnest":
		if operands[0].Usage.Type == nil {
			targets[0] = sqltype.Usage{}
			return true
		}
		input, result := plan.UnnestInputTypes(operands[0].Usage)
		if result == nil || input.IsArray() != (declared[0].Type.ID() == sqltype.AnyArray) {
			return false
		}
		targets[0] = input.Usage()
		return true
	default:
		if functions.NullCountFunctionKind(name) != 0 && functions.NullCountAllowed(true, raw.Variadic, len(operands)) {
			for i := range targets {
				targets[i] = operands[i].Usage
			}
			return true
		}
	}
	return false
}

func (b *Binder) sqlCallableAssumesKnown(raw parser.FunctionExpr, operands []functions.Argument, candidate SQLCallable) bool {
	if candidate.Targets != nil {
		var small [4]sqltype.Usage
		targets := small[:min(len(operands), len(small))]
		if len(operands) > len(small) {
			targets = make([]sqltype.Usage, len(operands))
		}
		copy(targets, candidate.Inputs)
		candidate.Targets = targets
		if !b.ProbeSQLCallable(raw, operands, &candidate) {
			return false
		}
	}
	for i, operand := range operands {
		target := candidate.Inputs[i]
		if candidate.Targets != nil {
			target = candidate.Targets[i]
		}
		if target.Type != nil && target.Type.Concrete() {
			if err := catalog.CanCoerce(b.BindingCatalog(), operand.Usage, target, sqltype.Implicit); err != nil {
				return false
			}
		}
	}
	return true
}
