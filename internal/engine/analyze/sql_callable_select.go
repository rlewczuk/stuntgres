package analyze

import (
	"fmt"
	"slices"
	"strings"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

// sqlCallableSelect is the run of one selectSQLCallable call: the written call,
// the facts its name gives, the candidates found on the search path, the
// analyzed operands and the selection being built. It lives on the stack of
// selectSQLCallable; its phases are methods.
type sqlCallableSelect struct {
	b                    *Binder
	raw                  parser.FunctionExpr
	selection            sqlCallableSelection
	name                 string
	cubeFamily           bool
	providerOverride     bool
	typeName             bool
	candidates           []SQLCallable
	hasSQL               bool
	hasCube              bool
	typeInquiryCandidate bool
	operands             []ComparisonOperand
	names                []string
	callArguments        []struct {
		dependencies []catalog.ExpressionDependency
		input        bool
	}
	familyArgs []functions.Argument

	resolutionOnlyCatalogSelect bool
}

func resolutionOnlyCatalogProvider(definition functions.Definition, name string) functions.RoutineProvider {
	if definition.ResolutionOnlyCatalogProvider != 0 && slices.Contains(definition.Names, name) {
		return definition.ResolutionOnlyCatalogProvider
	}
	return 0
}

// nameCanSelect classifies the written name (the extension families it
// belongs to, a provider override, a type-name call) and reports whether
// the name can select a SQL callable at all, before any catalog lookup.
func (r *sqlCallableSelect) nameCanSelect(cast *parser.CastExpr) bool {
	r.name = r.raw.Name.Parts[len(r.raw.Name.Parts)-1].Text
	r.cubeFamily = functions.CubeFunctionName(r.name) || functions.EarthFunctionName(r.name)
	hstoreFamily := extension.HstoreComparisonName(r.name) ||
		r.name == "hstore" ||
		r.name == "fetchval" ||
		r.name == "slice_array" ||
		r.name == "exist" ||
		r.name == "defined" ||
		r.name == "exists_all" ||
		r.name == "exists_any" ||
		r.name == "hs_contains" ||
		r.name == "hs_contained" ||
		r.name == "akeys" ||
		r.name == "avals" ||
		r.name == "skeys" ||
		r.name == "svals" ||
		r.name == "each" ||
		r.name == "hstore_to_array" ||
		r.name == "hstore_to_matrix" ||
		r.name == "hstore_to_json" ||
		r.name == "hstore_to_json_loose" ||
		r.name == "hstore_to_jsonb" ||
		r.name == "hstore_to_jsonb_loose"
	pgTrgmFamily := functions.PgTrgmProcedureName(r.name)
	// Canonical module names only admit catalog discovery. A selected sealed
	// declaration, never this hint or an unrelated cast, grants capability.
	r.providerOverride = r.b.hasProviderProcedureOverride(r.name) ||
		r.name == "insert_username" ||
		r.name == "moddatetime" ||
		r.name == "lo_manage" ||
		r.name == "is_valid" ||
		r.name == "make_valid" ||
		r.name == "isn_weak"
	if definition, ok := functions.Lookup(r.name); ok {
		r.resolutionOnlyCatalogSelect = r.raw.ResolutionOnly && resolutionOnlyCatalogProvider(definition, r.name) != 0
		r.providerOverride = r.providerOverride || definition.CatalogSelect || r.resolutionOnlyCatalogSelect
	}
	switch r.name {
	case "file_fdw_handler", "file_fdw_validator", "postgres_fdw_handler", "postgres_fdw_validator",
		"postgres_fdw_get_connections", "postgres_fdw_disconnect", "postgres_fdw_disconnect_all":
		r.providerOverride = true
	}
	if strings.HasPrefix(r.name, "gin_") && extension.BtreeGinRoutineName(r.name) {
		r.providerOverride = true
	}
	if routine.BtreeGiSTScalarSymbol(r.name) {
		r.providerOverride = true
	}
	if r.name == "check_primary_key" || r.name == "check_foreign_key" {
		r.providerOverride = true
	}
	// Installed statistics calls use catalog overload selection before binding.
	if r.name == "pgstatindex" ||
		r.name == "pgstathashindex" ||
		r.name == "pgstatginindex" ||
		r.name == "pgstattuple" ||
		r.name == "pgstattuple_approx" ||
		r.name == "pg_relpages" ||
		r.name == "pg_visibility_map" ||
		r.name == "pg_visibility" ||
		r.name == "pg_visibility_map_summary" {
		r.providerOverride = true
	}
	// Crosstab binding consumes the ordinary selector's genuine signature even
	// under its original installed spelling, before any relabel override exists.
	if r.name == "crosstab" || r.name == "crosstab2" || r.name == "crosstab3" || r.name == "crosstab4" {
		r.providerOverride = true
	}
	r.typeName = !r.raw.ProcedureCall && (cast != nil || r.b.typeNameCallable(r.raw.Name))
	if extension.IntarrayProcedureName(r.name) || extension.LtreePathProcedureName(r.name) ||
		r.name == "_intbig_in" || r.name == "_intbig_out" || r.name == "gtrgm_in" || r.name == "gtrgm_out" || r.name == "ghstore_in" || r.name == "ghstore_out" || r.name == "ltree_gist_in" || r.name == "ltree_gist_out" {
		r.providerOverride = true
	}
	if !r.raw.ProcedureCall &&
		!r.typeName &&
		!r.cubeFamily &&
		!hstoreFamily &&
		!pgTrgmFamily &&
		!extension.LtreeLqueryProcedureName(r.name) &&
		!extension.LtreeLtxtqueryProcedureName(r.name) &&
		!extension.LtreeHierarchyProcedureName(r.name) &&
		!extension.LtreeArrayProcedureName(r.name) &&
		!r.providerOverride &&
		!r.b.hasDynamicProcedureName(r.name) &&
		!catalog.HasBuiltinInternalRoutine(r.name) &&
		!extension.CubeComparisonName(r.name) &&
		!extension.CitextComparisonName(r.name) &&
		!extension.CitextPatternName(r.name) &&
		!extension.CitextRegexpName(r.name) &&
		!extension.CitextStringName(r.name) &&
		!r.b.BindingCatalog().HasCasts() {
		return false
	}
	return true
}

// lookupCandidates resolves the call's search path and collects the
// candidate routines of every namespace on it, with the facts that admit
// the call to catalog selection (hasSQL, hasCube, typeInquiryCandidate).
func (r *sqlCallableSelect) lookupCandidates() error {
	auth, err := r.b.BindingAuthorization()
	if err != nil {
		return err
	}
	path, err := r.b.Host.LookupNamespaces(auth, r.raw.Name, FunctionLookup)
	if err != nil {
		// PostgreSQL transforms written arguments and FILTER before reporting
		// function namespace errors. Keep the successful lookup path single-pass
		// and preserve non-namespace failures unchanged.
		if diagnostic, ok := err.(*sqlstate.Error); ok && (diagnostic.Code == "42501" || diagnostic.Code == "3F000") {
			for _, argument := range r.raw.Args {
				if _, argumentErr := r.b.callableOperand(argument); argumentErr != nil {
					return argumentErr
				}
			}
			if _, filterErr := r.b.AnalyzeAggregateFilter(parser.AggregateExpr{Filter: r.raw.Filter}); filterErr != nil {
				return filterErr
			}
		}
		return err
	}
	r.selection.auth = auth
	var seen map[catalog.ProcedureSignature]bool
	if len(r.raw.ArgNames) == 0 && !r.raw.ProcedureCall {
		seen = make(map[catalog.ProcedureSignature]bool)
	}
	r.hasSQL, r.hasCube = false, false
	r.typeInquiryCandidate = false
	for i := range path.Count() {
		for d := range catalog.DefinitionProceduresNamedAt(auth.ReadCatalog(), r.b.Host.DefinitionOf(auth), path.At(i), r.name) {
			if d.RoutineKind != catalog.FunctionRoutine &&
				d.RoutineKind != catalog.ProcedureRoutine &&
				d.RoutineKind != catalog.AggregateRoutine &&
				d.RoutineKind != catalog.WindowRoutine ||
				len(r.raw.ArgNames) == 0 && seen[d.Signature] {
				continue
			}
			if seen != nil {
				seen[d.Signature] = true
			}
			internalSignature := d.Result == 2281
			for part := range strings.SplitSeq(string(d.Signature), ",") {
				internalSignature = internalSignature || part == "2281"
			}
			if internalSignature {
				r.hasSQL = true
			}
			if d.DynamicCallable() {
				r.hasSQL = true
			}
			if (r.cubeFamily || extension.CubeComparisonName(r.name)) &&
				(extension.CubeProviderOf(d) == extension.StockCube || extension.EarthdistanceProviderOf(d) == extension.StockEarthdistance) {
				r.hasCube = true
			}
			if d.Implementation == extension.StockFileFDW || d.Implementation == extension.StockPostgresFDW {
				r.hasSQL = true
			}
			if d.Implementation == extension.StockBtreeGin || d.Implementation == extension.StockBtreeGiST {
				r.hasSQL = true
			}
			if extension.RefintProviderOf(d) == extension.StockRefint ||
				extension.CitextProviderOf(d) == extension.StockCitext ||
				extension.HstoreProviderOf(d) == extension.StockHstore ||
				extension.PgTrgmProviderOf(d) == extension.StockPgTrgm ||
				extension.LtreeProviderOf(d) == extension.StockLtree ||
				extension.IsnProviderOf(d) == extension.StockIsn {
				r.hasSQL = true
			}
			if extension.IntarrayProviderOf(d) == extension.StockIntarray &&
				d.Origin != nil &&
				(d.Origin.Declaration >= 4 && d.Origin.Declaration < extension.IntarrayEstimatorStart ||
					d.Origin.Declaration >= extension.IntarraySliceProcedureStart && d.Origin.Declaration < extension.IntarraySliceOperatorStart ||
					d.Origin.Declaration >= extension.IntarraySortProcedureStart && d.Origin.Declaration < extension.IntarrayQueryProcedureStart ||
					d.Origin.Declaration >= extension.IntarrayQueryProcedureStart && d.Origin.Declaration < extension.IntarrayQueryEstimatorSlot) {
				r.hasSQL = true
			}
			if !d.DynamicCallable() && d.Builtin == nil && d.Implementation == nil && !internalSignature {
				continue
			}
			if !r.raw.ProcedureCall && d.Builtin != nil && d.Builtin.Identity.ID == 1619 && d.Builtin.Providers&functions.CatalogRoutineProvider != 0 {
				r.typeInquiryCandidate = true
			}
			candidate, valid := SQLCallableShape(auth.ReadCatalog(), r.b.Host.DefinitionOf(auth), d, r.raw)
			if valid {
				candidate.Path = i
				r.candidates = append(r.candidates, candidate)
			}
		}
		if path.At(i).ObjectID == ids.PGCatalogNamespaceOID && len(r.raw.ArgNames) == 0 {
			for _, identity := range catalog.BuiltinRoutineIdentitiesNamed(r.name) {
				if seen[identity.Signature] {
					continue
				}
				result, ok := catalog.BuiltinRoutineResultByOID(identity.ID)
				if !ok {
					continue
				}
				internalSignature := result == 2281
				for part := range strings.SplitSeq(string(identity.Signature), ",") {
					internalSignature = internalSignature || part == "2281"
				}
				if !internalSignature {
					continue
				}
				// Released signature facts participate only in type selection.
				// They carry no provider authority and every applicable winner
				// is rejected by the INTERNAL guards before execution routing.
				declaration := &catalog.Procedure{
					ObjectAddress:   ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: identity.ID},
					ObjectNamespace: path.At(i),
					ObjectName:      identity.Name,
					Signature:       identity.Signature,
					RoutineKind:     catalog.FunctionRoutine,
					Result:          result,
				}
				candidate, valid := SQLCallableShape(auth.ReadCatalog(), r.b.Host.DefinitionOf(auth), declaration, r.raw)
				if valid {
					candidate.Path = i
					candidate.polymorphic = true // Run the type-only INTERNAL applicability probe.
					r.candidates = append(r.candidates, candidate)
				}
				if seen != nil {
					seen[identity.Signature] = true
				}
				r.hasSQL = true
			}
		}
	}
	return nil
}

func (r *sqlCallableSelect) checkOperandLabels() error {
	issue := functions.FunctionLabels(r.raw)
	switch {
	case issue.Malformed:
		return fmt.Errorf("invalid function argument labels")
	case issue.Positional:
		return expr.ErrorAt("42601", "positional argument cannot follow named argument", issue.Position)
	case issue.Duplicate != "":
		return expr.ErrorAt("42601", fmt.Sprintf("argument name %q used more than once", issue.Duplicate), issue.Position)
	}
	return nil
}

// analyzeOperands checks labels, analyzes every written argument and FILTER,
// and keeps the candidates whose probe accepts the analyzed arguments.
func (r *sqlCallableSelect) analyzeOperands() error {
	if !r.resolutionOnlyCatalogSelect {
		if err := r.checkOperandLabels(); err != nil {
			return err
		}
	}
	var err error
	r.operands = make([]ComparisonOperand, len(r.raw.Args))
	r.names = make([]string, len(r.raw.Args))
	// Applicability must analyze OUT, but its dependency purpose is known only
	// after selection. Keep each actual's captures separate until that point;
	// deduplicating them early would lose an executable sibling's purpose.
	if r.raw.ProcedureCall {
		r.callArguments = make([]struct {
			dependencies []catalog.ExpressionDependency
			input        bool
		}, len(r.raw.Args))
	}
	for i, arg := range r.raw.Args {
		previousDependencies := r.b.Dependencies
		if r.raw.ProcedureCall {
			r.b.Dependencies = nil
		}
		if r.typeInquiryCandidate {
			r.operands[i], err = r.b.comparisonTypeInquiryOperand(arg)
		} else {
			r.operands[i], err = r.b.callableOperand(arg)
		}
		if r.raw.ProcedureCall {
			r.callArguments[i].dependencies, r.b.Dependencies = r.b.Dependencies, previousDependencies
		}
		if err != nil {
			return err
		}
		r.names[i] = "unknown"
		if t := r.operands[i].descriptor(); t != nil {
			r.names[i] = r.b.DiagnosticTypeName(t)
		}
		if len(r.raw.ArgNames) > i && r.raw.ArgNames[i].Text != "" {
			r.names[i] = r.raw.ArgNames[i].Text + " => " + r.names[i]
		}
	}
	// PostgreSQL transforms FILTER after ordinary operands, before resolving
	// the signature or rejecting scalar-only call decorations.
	r.selection.filter, err = r.b.AnalyzeAggregateFilter(parser.AggregateExpr{Filter: r.raw.Filter})
	if err != nil {
		return err
	}
	// On the diagnostic-only route, written argument and FILTER errors take
	// precedence over label errors. Candidate probes still require valid labels.
	if r.resolutionOnlyCatalogSelect {
		if err := r.checkOperandLabels(); err != nil {
			return err
		}
	}
	var familyStorage [4]functions.Argument
	r.familyArgs = familyStorage[:min(len(r.operands), len(familyStorage))]
	if len(r.operands) > len(familyStorage) {
		r.familyArgs = make([]functions.Argument, len(r.operands))
	}
	for i, o := range r.operands {
		r.familyArgs[i] = functions.Argument{Expression: o.Node, Raw: o.raw}
		if o.descriptor() != nil {
			r.familyArgs[i].Usage = o.usage()
		}
	}
	viable := r.candidates[:0]
	for _, candidate := range r.candidates {
		if candidate.NamedDeclaration != nil || candidate.polymorphic {
			if candidate.NamedDeclaration == nil {
				candidate.Targets = make([]sqltype.Usage, len(candidate.Inputs))
				copy(candidate.Targets, candidate.Inputs)
			}
			if !r.b.ProbeSQLCallable(r.raw, r.familyArgs, &candidate) {
				continue
			}
		}
		viable = AppendSQLCallable(viable, candidate)
	}
	r.candidates = viable
	return nil
}

// selectWinner chooses the selected routine: an exact match of the operand
// types, the type-name shortcut of a one-argument call (done with the
// selection of a type-name target), or the single survivor of
// SelectSQLCallables. done reports that selectSQLCallable returns now.
func (r *sqlCallableSelect) selectWinner(cast *parser.CastExpr) (done bool, err error) {
	// Domain identities participate in exact lookup before base-type ranking.
	exact := -1
	for i, candidate := range r.candidates {
		match := true
		for j, o := range r.operands {
			if o.descriptor() != candidate.Inputs[j].Type {
				match = false
				break
			}
		}
		if match {
			if exact >= 0 {
				return true, r.b.functionResolutionErrorForTypes(r.raw.Name, r.raw.Pos, r.names, true)
			}
			exact = i
		}
	}
	if exact >= 0 {
		r.selection.SQLCallable = r.candidates[exact]
	} else {
		if !r.raw.ProcedureCall && len(r.operands) == 1 && len(r.raw.ArgNames) == 0 && !r.raw.Star && !r.raw.Variadic {
			annotation := parser.TypeName{Name: r.name, Quoted: true, Pos: r.raw.Pos}
			if len(r.raw.Name.Parts) == 2 {
				annotation.Schema = &r.raw.Name.Parts[0]
			}
			if cast != nil {
				annotation = cast.TypeName
			}
			if literal, ok := r.operands[0].raw.(parser.LiteralExpr); ok &&
				r.b.typeNameCallable(r.raw.Name) &&
				(literal.Value.Kind == parser.StringValue || literal.Value.Kind == parser.NullValue) {
				_, resolveErr := r.b.Host.ResolveAnnotationType(annotation, literal.Value.Kind == parser.NullValue)
				if resolveErr != nil {
					return true, resolveErr
				}
			}
			if target, coercion, ok := r.b.sqlFunctionCastTarget(annotation, r.operands[0]); ok {
				r.selection.typeNameTarget, r.selection.typeNamePlan, r.selection.typeNameOperand = target, coercion, r.operands[0]
				return true, nil
			}
		}
		assumed := false
		r.candidates = SelectSQLCallables(r.b.BindingCatalog(), r.candidates, r.operands, func(candidate SQLCallable, known *sqltype.Descriptor) bool {
			if !assumed {
				for i, o := range r.operands {
					if o.descriptor() == nil {
						r.familyArgs[i].Usage = known.Usage()
					}
				}
				assumed = true
			}
			return r.b.sqlCallableAssumesKnown(r.raw, r.familyArgs, candidate)
		})
		if len(r.candidates) != 1 {
			return true, r.b.functionResolutionErrorForTypes(r.raw.Name, r.raw.Pos, r.names, len(r.candidates) > 1)
		}
		r.selection.SQLCallable = r.candidates[0]
	}
	return false, nil
}

// checkWinner rejects a winner whose kind, polymorphic result, INTERNAL
// signature, call decorations or ordered-set direct arguments do not fit
// the call, and unifies the hypothetical-set argument targets.
func (r *sqlCallableSelect) checkWinner() error {
	if r.raw.ProcedureCall && r.selection.Procedure.RoutineKind != catalog.ProcedureRoutine {
		diagnostic := expr.ErrorAt("42809", catalog.ObjectNameText(r.raw.Name)+"("+strings.Join(r.names, ", ")+") is not a procedure", r.raw.Pos).(*sqlstate.Error)
		diagnostic.Hint = "To call a function, use SELECT."
		return diagnostic
	}
	if !r.raw.ProcedureCall && r.selection.Procedure.RoutineKind == catalog.ProcedureRoutine {
		diagnostic := expr.ErrorAt("42809", catalog.ObjectNameText(r.raw.Name)+"("+strings.Join(r.names, ", ")+") is a procedure", r.raw.Pos).(*sqlstate.Error)
		diagnostic.Hint = "To call a procedure, use CALL."
		return diagnostic
	}
	if r.selection.Procedure.RoutineDefinition() != nil && r.selection.polymorphic && r.selection.Signature.Result.Type == nil {
		return sqlstate.New("42804", "could not determine polymorphic type because input has type unknown")
	}
	if r.selection.Procedure.RoutineDefinition() != nil && r.selection.polymorphic {
		for _, input := range r.selection.Signature.Inputs {
			if input.Type == nil {
				return sqlstate.New("42804", "could not determine polymorphic type because input has type unknown")
			}
		}
	}
	if err := r.selection.internalCallError(r.raw.Pos); err != nil {
		return err
	}
	if r.resolutionOnlyCatalogSelect && r.selection.Procedure.Builtin != nil {
		if err := r.selectResolutionOnlyBinding(); err != nil {
			return err
		}
	}
	// The actual winner's kind determines whether decorations are legal,
	// before an unknown literal is converted to its selected formal type.
	if r.selection.Procedure.RoutineKind == catalog.FunctionRoutine {
		procedure := r.selection.Procedure
		if r.raw.Star && extension.DblinkProviderOf(procedure) == extension.StockDblink && procedure.Installed.Outputs != nil {
			name := catalog.ObjectNameText(r.raw.Name)
			return expr.ErrorAt("42809", name+"(*) specified, but "+name+" is not an aggregate function", r.raw.Pos)
		}
		if err := functions.CallDecorationError(r.raw); err != nil {
			return err
		}
	}
	if aggregate := r.selection.Procedure.Aggregate; aggregate != nil && aggregate.Definition.Kind != "n" && r.raw.Within {
		if len(r.raw.Args) > 99 {
			return expr.ErrorAt("54023", "aggregates cannot have more than 99 arguments", r.raw.Pos)
		}
		direct := len(r.raw.Args) - len(r.raw.Order)
		required := int(aggregate.Definition.DirectArgs)
		fixed := required - 1
		if !OwnedAggregateDirectCountValid(r.selection.Procedure, direct, len(r.raw.Order)) {
			diagnostic := r.b.functionResolutionErrorForTypes(r.raw.Name, r.raw.Pos, r.names, false).(*sqlstate.Error)
			noun := "arguments"
			if required == 1 {
				noun = "argument"
			}
			diagnostic.Hint = fmt.Sprintf(
				"There is an ordered-set aggregate %s, but it requires %d direct %s, not %d.",
				catalog.ObjectNameText(r.raw.Name),
				required,
				noun,
				direct,
			)
			if aggregate.Variadic && aggregate.Definition.Kind == "h" {
				diagnostic.Hint = fmt.Sprintf(
					"To use the hypothetical-set aggregate %s, the number of hypothetical direct arguments (here %d) must match the number of ordering columns (here %d).",
					catalog.ObjectNameText(r.raw.Name),
					direct-fixed,
					len(r.raw.Order),
				)
			}
			return diagnostic
		}
	}
	if aggregate := r.selection.Procedure.Aggregate; aggregate != nil && aggregate.Variadic && aggregate.Definition.Kind == "h" && r.raw.Within {
		direct := len(r.raw.Args) - len(r.raw.Order)
		prefix := direct - len(r.raw.Order)
		if prefix >= 0 {
			r.selection.Targets = append([]sqltype.Usage(nil), r.selection.Targets...)
			if len(r.selection.Targets) == 0 {
				r.selection.Targets = append(r.selection.Targets, r.selection.Inputs...)
			}
			for i := range r.raw.Order {
				pair := []functions.Argument{r.familyArgs[direct+i], r.familyArgs[prefix+i]}
				usage, e := r.b.CommonArgumentUsage(pair, "WITHIN GROUP")
				if e != nil {
					return e
				}
				r.selection.Targets[direct+i], r.selection.Targets[prefix+i] = usage, usage
			}
		}
	}
	return nil
}

// An exact written claim admits discovery, not execution through that name.
// The winner must have its own opted-in builtin recipe to leave ResolutionOnly.
func (r *sqlCallableSelect) selectResolutionOnlyBinding() error {
	d := r.selection.Procedure
	binding, err := callableProviderBindingName(r.selection.auth.ReadCatalog(), d)
	if err != nil {
		return err
	}
	definition, _ := functions.Lookup(binding)
	if d.Builtin.Providers&resolutionOnlyCatalogProvider(definition, binding) == 0 {
		return nil
	}
	if len(r.raw.ArgNames) != 0 && definition.SharedGates && !definition.OwnsLabels {
		return r.b.SignatureError(r.raw.Name, r.raw.Pos, r.names)
	}
	r.selection.resolutionOnlyBinding = binding
	return nil
}

// coerceArguments coerces every analyzed argument to the winner's input
// target and records the argument dependencies with their purpose.
func (r *sqlCallableSelect) coerceArguments() error {
	var err error
	r.selection.args = make([]expr.Expr, len(r.operands))
	r.selection.properties = expr.Properties{Volatility: r.selection.Procedure.Volatility}
	if r.raw.ProcedureCall {
		for _, source := range r.selection.InputMap {
			if source.Start >= 0 {
				for i := source.Start; i < source.Start+source.Count; i++ {
					r.callArguments[i].input = true
				}
			}
		}
	}
	for i, o := range r.operands {
		if o.lookupUsage.Type != nil {
			return expr.ErrorAt("0A000", "unsupported array element type", o.raw.SourcePosition())
		}
		if i == 0 &&
			len(r.operands) == 1 &&
			r.selection.Procedure.Builtin != nil &&
			r.selection.Procedure.Builtin.Identity.ID == 1619 &&
			r.selection.Procedure.Builtin.Providers&functions.CatalogRoutineProvider != 0 &&
			o.typeInquiryUnknown.CastType != nil {
			witness := o.typeInquiryUnknown
			r.selection.typeInquiryUnknown = &witness
			address := ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(witness.CastType.ID())}
			descriptor, ok := r.b.definitionDescriptor(address)
			if !ok {
				return fmt.Errorf("stuntgres: missing selected unknown cast authority")
			}
			r.b.dependency(r.b.Host.CatalogOwner().Domain.Ref(r.b.BindingCatalog().Epoch(), address), descriptor.Revision())
			r.selection.args[i] = o.Node
		}
		if i == 0 &&
			len(r.operands) == 1 &&
			r.selection.Procedure.Builtin != nil &&
			r.selection.Procedure.Builtin.Identity.ID == 1619 &&
			r.selection.Procedure.Builtin.Providers&functions.CatalogRoutineProvider != 0 &&
			o.typeInquiryStringIO != nil {
			r.selection.typeInquiryStringIO = o.typeInquiryStringIO
			r.selection.args[i] = o.Node
		}
		target := r.selection.Inputs[i]
		if r.selection.Targets != nil {
			target = r.selection.Targets[i]
		}
		if target.Type != nil &&
			target.Type.Concrete() &&
			(r.selection.Procedure.DynamicCallable() ||
				r.selection.Procedure.Implementation == extension.StockFileFDW ||
				r.selection.Procedure.Implementation == extension.StockPostgresFDW ||
				r.selection.Procedure.Implementation == extension.StockBtreeGiST ||
				extension.CitextProviderOf(r.selection.Procedure) == extension.StockCitext ||
				extension.HstoreProviderOf(r.selection.Procedure) == extension.StockHstore ||
				extension.PgTrgmProviderOf(r.selection.Procedure) == extension.StockPgTrgm ||
				r.selection.Procedure.Builtin != nil && r.selection.Procedure.Builtin.Providers&functions.CastRoutineProvider != 0 ||
				extension.CubeProviderOf(r.selection.Procedure) == extension.StockCube ||
				extension.EarthdistanceProviderOf(r.selection.Procedure) == extension.StockEarthdistance ||
				r.selection.resolutionOnlyBinding != "" && o.Node != nil ||
				o.descriptor() != nil) {
			previousDependencies := r.b.Dependencies
			if r.raw.ProcedureCall {
				r.b.Dependencies = r.callArguments[i].dependencies
			}
			r.selection.args[i], err = r.b.CoerceConditional(o, target, "function")
			if r.raw.ProcedureCall {
				r.callArguments[i].dependencies, r.b.Dependencies = r.b.Dependencies, previousDependencies
			}
			if err != nil {
				return err
			}
			r.selection.properties = expr.MergeProperties(r.selection.properties, r.selection.args[i].Properties())
		} else if o.descriptor() != nil {
			// Unknown literals and parameters retain their raw occurrence for
			// the winning family. Known operands are never analyzed twice.
			r.selection.args[i] = o.Node
		}
	}
	for _, argument := range r.callArguments {
		for _, dependency := range argument.dependencies {
			purpose := dependency.Purpose
			if !argument.input {
				purpose = catalog.OperandDependency
			}
			r.b.captureDependency(dependency.Ref, dependency.Revision, purpose)
		}
	}
	return nil
}
