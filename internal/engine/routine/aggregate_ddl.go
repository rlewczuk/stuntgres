package routine

import (
	"fmt"
	"strconv"
	"strings"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ddl"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

// StageCreateAggregate publishes a single real procedure/aggregate declaration
// through the ordinary schema stage. No state or support body executes here.
func StageCreateAggregate(h DDLHost, auth ddl.Authority, s *parser.CreateAggregate, input sqltype.InputEnvironment) error {
	ns, auth, err := h.CreationNamespace(auth, s.Name)
	if err != nil {
		return err
	}
	if err = h.CheckCreateIn(auth, ns); err != nil {
		return err
	}
	opts, err := parseAggregateOptions(s)
	if err != nil {
		return err
	}
	args, err := resolveAggregateArguments(h, auth, s, &opts)
	if err != nil {
		return err
	}
	var casts binaryRecipeCapture
	function, err := bindTransition(h, auth, &opts, &args, &casts)
	if err != nil {
		return err
	}
	if err = bindSupportSlots(h, auth, &opts, &args, &casts); err != nil {
		return err
	}
	if len(opts.sort.Parts) != 0 {
		if len(s.Arguments) != 1 {
			return sqlstate.New("42P13", "sort operator can only be specified for single-argument aggregates")
		}
		operator, e := findUtilityOperator(h, auth, parser.OperatorSignature{Name: opts.sort, Left: s.Arguments[0].Type, Right: s.Arguments[0].Type})
		if e != nil {
			return e
		}
		opts.definition.SortOperator = operator.Address().ObjectID
	}
	if opts.definition.HasInitial {
		if err = h.ValidateAggregateInitial(auth, args.inputs[0], opts.definition.Initial, input); err != nil {
			return err
		}
	}
	aggregateResult, err := bindFinalFunction(h, auth, &opts, &args, &casts)
	if err != nil {
		return err
	}
	if err = checkTransitionImplementation(function, aggregateResult, &args); err != nil {
		return err
	}
	if opts.movingStateType.Name != "" {
		if err = bindMovingAggregate(h, auth, input, &opts, &args, &casts, aggregateResult); err != nil {
			return err
		}
	}
	d := &catalog.Procedure{
		ObjectAddress:   ids.ObjectAddress{ClassID: ids.ProcedureClassID},
		ObjectNamespace: ns.Address,
		ObjectName:      s.Name.Parts[len(s.Name.Parts)-1].Text,
		Signature:       catalog.ProcedureSignature(strings.Join(args.signature, ",")),
		RoutineKind:     catalog.AggregateRoutine,
		Result:          ids.OID(aggregateResult.Type.ID()),
		Owner:           h.AccessView(auth).State.CurrentUser,
		Volatility:      expr.Immutable,
		Display:         catalog.RoutineDisplay{Language: catalog.InternalRoutineLanguage, Source: "aggregate_dummy"},
		Aggregate:       &catalog.OwnedAggregate{Definition: opts.definition},
	}
	if h.DefinitionLookup(auth, catalog.DescriptorNameKey(d)) != (ids.ObjectAddress{}) {
		return sqlstate.New("42723", fmt.Sprintf("function %q already exists with same argument types", d.Name()))
	}
	oid, err := h.AllocateOID()
	if err != nil {
		return err
	}
	d.ObjectAddress.ObjectID = oid
	d.ObjectRevision, err = h.Revision()
	if err != nil {
		return err
	}
	opts.definition.Function, opts.definition.Functions[0], opts.definition.TransitionType = oid, function.Address().ObjectID, ids.OID(args.inputs[0].Type.ID())
	d.Aggregate.Definition = opts.definition
	d.Aggregate.Variadic = args.variadic
	for _, argument := range s.Arguments {
		if argument.Name.Text != "" {
			d.Aggregate.ArgumentNames = make([]string, len(s.Arguments))
			for i, argument := range s.Arguments {
				d.Aggregate.ArgumentNames[i] = argument.Name.Text
			}
			break
		}
	}
	d.Aggregate.BinaryRecipe = casts.recipe
	d.Aggregate.Parallel = opts.parallel
	d.ACL = h.CreationACL(d.Owner, d.Namespace(), authorization.DefaultRoutines)
	if err = h.Context().Err(); err != nil {
		return err
	}
	return ddl.CreateCommand(h.Stage(), "CREATE AGGREGATE", d)
}

// aggregateOptions is what the option list of one CREATE AGGREGATE says, before any name or type is resolved.
type aggregateOptions struct {
	support, final, moving, inverse, movingFinal, sort parser.ObjectName
	// additional holds the combine (2), serial (3) and deserial (4) function names at their definition.Functions slots.
	additional                 [5]parser.ObjectName
	stateType, movingStateType parser.TypeName
	parallel                   byte
	definition                 catalog.AggregateDefinition
}

// aggregateArguments are the resolved state and argument types of one CREATE AGGREGATE: inputs is the
// transition state followed by the aggregated arguments, declarations every declared argument.
type aggregateArguments struct {
	inputs, declarations []sqltype.Usage
	signature            []string
	variadic             bool
	direct               int
	movingState          sqltype.Usage
}

// binaryRecipeCapture admits a support function's declared input types and records in recipe the
// binary-coercible casts the admission used.
type binaryRecipeCapture struct {
	view   catalog.Read
	recipe *catalog.AggregateBinaryRecipe
}

// admit reports whether source reaches target without run-time coercion.
func (c *binaryRecipeCapture) admit(source, target sqltype.Usage) bool {
	if source.Type == target.Type && (source.Type.ID() == sqltype.Any || source.Type.ID() == sqltype.Internal) {
		return true
	}
	address, ok := catalog.ImplicitBinaryCast(c.view, source.Type.ID(), target.Type.ID())
	if !ok {
		return false
	}
	if address.ObjectID != 0 && !sqltype.BinaryCoercible(source.Type, target.Type) {
		edge, found := c.view.Get(address).(*catalog.Cast)
		if !found {
			return false
		}
		if c.recipe == nil {
			c.recipe = &catalog.AggregateBinaryRecipe{}
		}
		for _, old := range c.recipe.Casts {
			if old.Pair() == edge.Pair() {
				return true
			}
		}
		c.recipe.Casts = append(c.recipe.Casts, *edge)
	}
	_, err := catalog.AggregateConversion(c.recipe, source, target)
	return err == nil
}

// parseAggregateOptions reads the option list and applies the rules that need no catalog: required
// stype and sfunc, and the moving-aggregate options that need mstype.
func parseAggregateOptions(s *parser.CreateAggregate) (aggregateOptions, error) {
	var err error
	opts := aggregateOptions{parallel: 'u', definition: catalog.AggregateDefinition{Kind: "n", FinalModify: "r", MovingFinalModify: "r"}}
	if s.Ordered {
		opts.definition.Kind, opts.definition.DirectArgs, opts.definition.FinalModify, opts.definition.MovingFinalModify = "o", int16(s.DirectArgs), "w", "w"
	}
	for _, option := range s.Options {
		switch option.Name {
		case "sfunc":
			opts.support, err = operatorOptionName(option)
		case "finalfunc":
			opts.final, err = operatorOptionName(option)
		case "finalfunc_extra":
			opts.definition.FinalExtra, err = aggregateOptionBoolean(option)
		case "hypothetical":
			var hypothetical bool
			hypothetical, err = aggregateOptionBoolean(option)
			if err == nil && hypothetical {
				if !s.Ordered {
					return aggregateOptions{}, sqlstate.New("42P13", "only ordered-set aggregates can be hypothetical")
				}
				opts.definition.Kind = "h"
			}
		case "finalfunc_modify":
			opts.definition.FinalModify, err = aggregateModify(option)
		case "msfunc":
			opts.moving, err = operatorOptionName(option)
		case "minvfunc":
			opts.inverse, err = operatorOptionName(option)
		case "mstype":
			opts.movingStateType, err = operatorOptionType(option)
		case "mfinalfunc":
			opts.movingFinal, err = operatorOptionName(option)
		case "mfinalfunc_extra":
			opts.definition.MovingFinalExtra, err = aggregateOptionBoolean(option)
		case "mfinalfunc_modify":
			opts.definition.MovingFinalModify, err = aggregateModify(option)
		case "minitcond":
			opts.definition.MovingInitial, err = aggregateInitialText(option)
			opts.definition.HasMovingInitial = true
		case "stype":
			opts.stateType, err = operatorOptionType(option)
		case "combinefunc", "serialfunc", "deserialfunc":
			slot := 2
			if option.Name == "serialfunc" {
				slot = 3
			} else if option.Name == "deserialfunc" {
				slot = 4
			}
			opts.additional[slot], err = operatorOptionName(option)
		case "sortop":
			opts.sort, err = operatorOptionName(option)
		case "parallel":
			var value parser.ObjectName
			value, err = operatorOptionName(option)
			if err == nil && len(value.Parts) == 1 {
				switch strings.ToLower(value.Parts[0].Text) {
				case "safe":
					opts.parallel = 's'
				case "restricted":
					opts.parallel = 'r'
				case "unsafe":
					opts.parallel = 'u'
				default:
					err = sqlstate.New("42601", `parameter "parallel" must be SAFE, RESTRICTED, or UNSAFE`)
				}
			} else {
				err = sqlstate.New("42601", `parameter "parallel" must be SAFE, RESTRICTED, or UNSAFE`)
			}
		case "initcond":
			opts.definition.Initial, err = aggregateInitialText(option)
			opts.definition.HasInitial = true
		case "sspace", "msspace":
			n, e := aggregateSpace(option)
			err = e
			if option.Name == "sspace" {
				opts.definition.TransitionSpace = n
			} else {
				opts.definition.MovingSpace = n
			}
		default:
			return aggregateOptions{}, expr.ErrorAt("0A000", "aggregate option "+option.Name+" is unsupported", option.Pos)
		}
		if err != nil {
			return aggregateOptions{}, err
		}
	}
	if opts.stateType.Name == "" {
		return aggregateOptions{}, sqlstate.New("42P13", "aggregate stype must be specified")
	}
	if len(opts.support.Parts) == 0 {
		return aggregateOptions{}, sqlstate.New("42P13", "aggregate sfunc must be specified")
	}
	if opts.movingStateType.Name != "" {
		if len(opts.moving.Parts) == 0 {
			return aggregateOptions{}, sqlstate.New("42P13", "aggregate msfunc must be specified when mstype is specified")
		}
		if len(opts.inverse.Parts) == 0 {
			return aggregateOptions{}, sqlstate.New("42P13", "aggregate minvfunc must be specified when mstype is specified")
		}
	} else {
		for _, option := range []struct {
			name    string
			present bool
		}{
			{"msfunc", len(opts.moving.Parts) != 0}, {"minvfunc", len(opts.inverse.Parts) != 0},
			{"mfinalfunc", len(opts.movingFinal.Parts) != 0}, {"msspace", opts.definition.MovingSpace != 0},
			{"minitcond", opts.definition.HasMovingInitial},
		} {
			if option.present {
				return aggregateOptions{}, sqlstate.New("42P13", "aggregate "+option.name+" must not be specified without mstype")
			}
		}
	}
	return opts, nil
}

// resolveAggregateArguments resolves the state and argument types and checks the signature rules:
// internal state, serialization pairs, parameter names and modes, VARIADIC, direct and hypothetical arguments.
func resolveAggregateArguments(h DDLHost, auth ddl.Authority, s *parser.CreateAggregate, opts *aggregateOptions) (aggregateArguments, error) {
	var err error
	resolve := func(raw parser.TypeName) (sqltype.Usage, error) {
		id, err := h.ResolveRegtype(auth, raw)
		if err != nil {
			return sqltype.Usage{}, err
		}
		if err = checkOperatorArgumentUsage(h, auth, id); err != nil {
			return sqltype.Usage{}, err
		}
		typ, ok := h.DefinitionType(auth, sqltype.ID(id))
		if !ok || !typ.Concrete() && typ.ID() != sqltype.Internal && !(s.Ordered && typ.ID() == sqltype.Any) {
			return sqltype.Usage{}, expr.ErrorAt("0A000", "aggregate types must be concrete", raw.Pos)
		}
		return typ.Usage(), nil
	}
	declarations := make([]sqltype.Usage, len(s.Arguments))
	inputs := make([]sqltype.Usage, 1, len(s.Arguments)+1)
	inputs[0], err = resolve(opts.stateType)
	if err != nil {
		return aggregateArguments{}, err
	}
	if !inputs[0].Type.Concrete() && inputs[0].Type.ID() != sqltype.Internal {
		return aggregateArguments{}, sqlstate.New("0A000", "aggregate state type must be concrete")
	}
	if inputs[0].Type.ID() == sqltype.Internal {
		av := h.AccessView(auth)
		actor, e := av.Roles.Descriptor(av.State.CurrentUser)
		if e != nil {
			return aggregateArguments{}, e
		}
		if !actor.Superuser {
			return aggregateArguments{}, sqlstate.New("42P13", "aggregate transition data type cannot be internal")
		}
	}
	if (len(opts.additional[3].Parts) == 0) != (len(opts.additional[4].Parts) == 0) {
		return aggregateArguments{}, sqlstate.New("42P13", "must specify both or neither of serialization and deserialization functions")
	}
	if len(opts.additional[3].Parts) != 0 && inputs[0].Type.ID() != sqltype.Internal {
		return aggregateArguments{}, sqlstate.New("42P13", "serialization functions may be specified only when the aggregate transition data type is internal")
	}
	signature := make([]string, len(s.Arguments))
	variadic := false
	for i, argument := range s.Arguments {
		if argument.Name.Text == "" {
			continue
		}
		for _, prior := range s.Arguments[:i] {
			if prior.Name.Text == argument.Name.Text {
				return aggregateArguments{}, sqlstate.New("42P13", fmt.Sprintf("parameter name %q used more than once", argument.Name.Text))
			}
		}
	}
	for i, arg := range s.Arguments {
		if arg.Mode != parser.GrantRoutineArgumentModeDefault &&
			arg.Mode != parser.GrantRoutineArgumentModeIn &&
			arg.Mode != parser.GrantRoutineArgumentModeVariadic {
			return aggregateArguments{}, expr.ErrorAt("0A000", "aggregates cannot have output arguments", arg.Pos)
		}
		if variadic {
			return aggregateArguments{}, expr.ErrorAt("42P13", "VARIADIC parameter must be the last input parameter", arg.Pos)
		}
		if !s.Ordered && arg.Mode == parser.GrantRoutineArgumentModeVariadic {
			return aggregateArguments{}, expr.ErrorAt("0A000", "aggregate arguments must be ordinary inputs", arg.Pos)
		}
		declarations[i], err = resolve(arg.Type)
		if err != nil {
			return aggregateArguments{}, err
		}
		if arg.Mode == parser.GrantRoutineArgumentModeVariadic {
			variadic = true
			if declarations[i].Type.ID() != sqltype.Any && !declarations[i].Type.IsArray() {
				return aggregateArguments{}, expr.ErrorAt("42P13", "VARIADIC parameter must be an array", arg.Pos)
			}
		} else if !declarations[i].Type.Concrete() && declarations[i].Type.ID() != sqltype.Internal {
			return aggregateArguments{}, expr.ErrorAt("0A000", "aggregate types must be concrete", arg.Pos)
		}
		signature[i] = strconv.FormatUint(uint64(declarations[i].Type.ID()), 10)
	}
	// INTERNAL state is available only to a superuser creating the aggregate.
	// This is not a requirement on its eventual owner or on execution.
	checkCreatorState := func(state sqltype.Usage) error {
		if state.Type.ID() != sqltype.Internal {
			return nil
		}
		view := h.AccessView(auth)
		actor, e := view.Roles.Descriptor(view.State.CurrentUser)
		if e != nil {
			return e
		}
		return checkAggregateCreatorState(state, actor.Superuser)
	}
	if err = checkCreatorState(inputs[0]); err != nil {
		return aggregateArguments{}, err
	}
	var movingState sqltype.Usage
	if opts.movingStateType.Name != "" {
		movingState, err = resolve(opts.movingStateType)
		if err != nil {
			return aggregateArguments{}, err
		}
		if err = checkCreatorState(movingState); err != nil {
			return aggregateArguments{}, err
		}
	}
	// Function parameter rules precede aggregate-specific variadic restrictions.
	if s.Ordered && variadic && declarations[len(declarations)-1].Type.ID() != sqltype.Any {
		return aggregateArguments{}, sqlstate.New("0A000", "a variadic ordered-set aggregate must use VARIADIC type ANY")
	}
	if len(declarations) > 99 {
		return aggregateArguments{}, sqlstate.New("54023", "aggregates cannot have more than 99 arguments")
	}
	direct := s.DirectArgs
	if direct < 0 || direct > len(declarations) {
		return aggregateArguments{}, sqlstate.New("42P13", "invalid aggregate direct argument count")
	}
	rows := declarations[direct:]
	if variadic && direct == len(declarations) {
		rows = declarations[len(declarations)-1:]
	}
	if opts.definition.Kind == "h" {
		if variadic && direct != len(declarations) {
			return aggregateArguments{}, sqlstate.New("42P13", "a hypothetical-set aggregate must have direct arguments matching its aggregated arguments")
		}
		if direct < len(rows) {
			return aggregateArguments{}, sqlstate.New("42P13", "a hypothetical-set aggregate must have direct arguments matching its aggregated arguments")
		}
		for i, row := range rows {
			if declarations[direct-len(rows)+i].Type != row.Type {
				return aggregateArguments{}, sqlstate.New("42P13", "a hypothetical-set aggregate must have direct arguments matching its aggregated arguments")
			}
		}
	}
	inputs = append(inputs, rows...)
	return aggregateArguments{inputs: inputs, declarations: declarations, signature: signature, variadic: variadic, direct: direct, movingState: movingState}, nil
}

// bindTransition selects the transition function (sfunc) and checks its result, privilege and strictness.
func bindTransition(h DDLHost, auth ddl.Authority, opts *aggregateOptions, args *aggregateArguments, casts *binaryRecipeCapture) (*catalog.Procedure, error) {
	function, formals, result, err := h.SelectAggregateSupport(auth, opts.support, args.inputs)
	if err != nil {
		return nil, err
	}
	types := make([]string, len(formals))
	for i, u := range formals {
		types[i] = u.Type.DiagnosticName()
	}
	diagnosticName := catalog.ObjectNameText(opts.support) + "(" + strings.Join(types, ", ") + ")"
	if function.Builtin != nil && function.Builtin.ReturnsSet {
		return nil, sqlstate.New("42804", "function "+diagnosticName+" returns a set")
	}
	casts.view = h.AccessView(auth).Catalog
	for i, u := range args.inputs {
		if !casts.admit(u, formals[i]) {
			return nil, sqlstate.New("42804", "function "+diagnosticName+" requires run-time type coercion")
		}
	}
	if result.Type != args.inputs[0].Type {
		return nil, sqlstate.New("42804", "return type of transition function "+catalog.ObjectNameText(opts.support)+" is not "+args.inputs[0].Type.DiagnosticName())
	}
	if err = ddl.Check(h, auth, access.Requirement{Object: ddl.ObjectRef(h, auth, function.Address()), Privileges: authorization.ExecutePrivilege}); err != nil {
		return nil, err
	}
	if function.Strict && !opts.definition.HasInitial && (len(args.declarations) == 0 || !casts.admit(args.declarations[0], args.inputs[0])) {
		return nil, sqlstate.New("42P13", "must not omit initial value when transition function is strict and transition type is not compatible with input type")
	}
	return function, nil
}

// bindSupportSlots selects the combine, serialization and deserialization functions into their slots.
func bindSupportSlots(h DDLHost, auth ddl.Authority, opts *aggregateOptions, args *aggregateArguments, casts *binaryRecipeCapture) error {
	var err error
	for slot := 2; slot <= 4; slot++ {
		name := opts.additional[slot]
		if len(name.Parts) == 0 {
			continue
		}
		arguments := []sqltype.Usage{args.inputs[0], args.inputs[0]}
		expected := args.inputs[0].Type
		label := "combine"
		if slot == 3 {
			arguments = arguments[:1]
			expected, _ = h.DefinitionType(auth, sqltype.Bytea)
			label = "serialization"
		} else if slot == 4 {
			arguments[0].Type, _ = h.DefinitionType(auth, sqltype.Bytea)
			arguments[0] = arguments[0].Type.Usage()
			label = "deserialization"
		}
		selected, formal, result, e := h.SelectAggregateSupport(auth, name, arguments)
		if e != nil {
			return e
		}
		if result.Type != expected {
			return sqlstate.New("42804", "return type of "+label+" function "+catalog.ObjectNameText(name)+" is not "+expected.DiagnosticName())
		}
		if slot == 2 && args.inputs[0].Type.ID() == sqltype.Internal && selected.Strict {
			return sqlstate.New("42P13", "combine function with transition type internal must not be declared STRICT")
		}
		for i, u := range arguments {
			if !casts.admit(u, formal[i]) {
				return sqlstate.New("42804", "function "+catalog.ObjectNameText(name)+" requires run-time type coercion")
			}
		}
		if err = ddl.Check(h, auth, access.Requirement{Object: ddl.ObjectRef(h, auth, selected.Address()), Privileges: authorization.ExecutePrivilege}); err != nil {
			return err
		}
		if selected.RoutineDefinition() == nil &&
			(selected.Builtin == nil || selected.Builtin.Providers == 0) &&
			selected.Implementation == nil &&
			!aggregateInternalSupport(selected, slot) {
			return sqlstate.New("0A000", "aggregate "+label+" function has no native implementation")
		}
		opts.definition.Functions[slot] = selected.Address().ObjectID
	}
	return nil
}

// bindFinalFunction selects the final function, if any, and returns the aggregate's result type.
func bindFinalFunction(h DDLHost, auth ddl.Authority, opts *aggregateOptions, args *aggregateArguments, casts *binaryRecipeCapture) (sqltype.Usage, error) {
	var err error
	aggregateResult := args.inputs[0]
	if len(opts.final.Parts) != 0 {
		finalInputs := aggregateFinalDeclarationInputs(args.inputs[0], args.declarations, args.direct, opts.definition.FinalExtra)
		final, finalFormals, finalResult, e := h.SelectAggregateSupport(auth, opts.final, finalInputs)
		if e != nil {
			return sqltype.Usage{}, e
		}
		finalTypes := make([]string, len(finalFormals))
		for i, formal := range finalFormals {
			finalTypes[i] = formal.Type.DiagnosticName()
		}
		finalDiagnostic := catalog.ObjectNameText(opts.final) + "(" + strings.Join(finalTypes, ", ") + ")"
		if final.Builtin != nil && final.Builtin.ReturnsSet {
			return sqltype.Usage{}, sqlstate.New("42804", "function "+finalDiagnostic+" returns a set")
		}
		for i, actual := range finalInputs {
			if !casts.admit(actual, finalFormals[i]) {
				return sqltype.Usage{}, sqlstate.New("42804", "function "+finalDiagnostic+" requires run-time type coercion")
			}
		}
		if final.Strict && opts.definition.FinalExtra {
			return sqltype.Usage{}, sqlstate.New("42P13", "final function with extra arguments must not be declared STRICT")
		}
		if final.RoutineDefinition() == nil && (final.Builtin == nil || final.Builtin.Providers == 0) && final.Implementation == nil {
			return sqltype.Usage{}, sqlstate.New("0A000", "aggregate final function has no native implementation")
		}
		if err = ddl.Check(h, auth, access.Requirement{Object: ddl.ObjectRef(h, auth, final.Address()), Privileges: authorization.ExecutePrivilege}); err != nil {
			return sqltype.Usage{}, err
		}
		if err = checkOperatorArgumentUsage(h, auth, ids.OID(finalResult.Type.ID())); err != nil {
			return sqltype.Usage{}, err
		}
		opts.definition.Functions[1] = final.Address().ObjectID
		aggregateResult = finalResult
	}
	return aggregateResult, nil
}

// checkTransitionImplementation checks the internal result rule and that the transition function can run.
func checkTransitionImplementation(function *catalog.Procedure, aggregateResult sqltype.Usage, args *aggregateArguments) error {
	if aggregateResult.Type.ID() == sqltype.Internal {
		safe := false
		for _, u := range args.declarations {
			safe = safe || u.Type.ID() == sqltype.Internal
		}
		if !safe {
			return &sqlstate.Error{
				Severity:            "ERROR",
				SeverityUnlocalized: "ERROR",
				Code:                "42P13",
				Message:             `unsafe use of pseudo-type "internal"`,
				Detail:              "A result of type internal requires at least one input of type internal.",
			}
		}
	}
	if args.inputs[0].Type.ID() == sqltype.Internal &&
		!functions.IsAggregateContextSupport(uint32(function.Address().ObjectID)) &&
		!aggregateInternalSupport(function, 0) {
		return sqlstate.New("0A000", "aggregate transition function has no aggregate-context implementation")
	}
	if function.RoutineDefinition() == nil &&
		(function.Builtin == nil || function.Builtin.Providers == 0) &&
		function.Implementation == nil &&
		!aggregateInternalSupport(function, 0) {
		return sqlstate.New("0A000", "aggregate transition function has no native implementation")
	}
	return nil
}

// bindMovingAggregate selects the moving-aggregate functions (msfunc, minvfunc, mfinalfunc) and checks them
// against the plain implementation.
func bindMovingAggregate(h DDLHost, auth ddl.Authority, input sqltype.InputEnvironment, opts *aggregateOptions, args *aggregateArguments,
	casts *binaryRecipeCapture, aggregateResult sqltype.Usage) error {
	var err error
	movingInputs := append([]sqltype.Usage(nil), args.inputs...)
	movingInputs[0] = args.movingState
	selectSupport := func(name parser.ObjectName, actual []sqltype.Usage) (*catalog.Procedure, sqltype.Usage, error) {
		selected, declared, result, e := h.SelectAggregateSupport(auth, name, actual)
		if e != nil {
			return nil, sqltype.Usage{}, e
		}
		names := make([]string, len(declared))
		for i, formal := range declared {
			names[i] = formal.Type.DiagnosticName()
		}
		diagnostic := catalog.ObjectNameText(name) + "(" + strings.Join(names, ", ") + ")"
		if selected.Builtin != nil && selected.Builtin.ReturnsSet {
			return nil, result, sqlstate.New("42804", "function "+diagnostic+" returns a set")
		}
		for i, source := range actual {
			if !casts.admit(source, declared[i]) {
				return nil, result, sqlstate.New("42804", "function "+diagnostic+" requires run-time type coercion")
			}
		}
		if selected.RoutineDefinition() == nil && (selected.Builtin == nil || selected.Builtin.Providers == 0) && selected.Implementation == nil {
			return nil, result, sqlstate.New("0A000", "aggregate support function has no native implementation")
		}
		e = ddl.Check(h, auth, access.Requirement{Object: ddl.ObjectRef(h, auth, selected.Address()), Privileges: authorization.ExecutePrivilege})
		return selected, result, e
	}
	moving, movingResult, e := selectSupport(opts.moving, movingInputs)
	if e != nil {
		return e
	}
	if movingResult.Type != movingInputs[0].Type {
		return sqlstate.New("42804", "return type of transition function "+catalog.ObjectNameText(opts.moving)+" is not "+movingInputs[0].Type.DiagnosticName())
	}
	if moving.Strict && !opts.definition.HasMovingInitial && (len(args.declarations) == 0 || !casts.admit(args.declarations[0], movingInputs[0])) {
		return sqlstate.New("42P13", "must not omit initial value when transition function is strict and transition type is not compatible with input type")
	}
	inverse, inverseResult, e := selectSupport(opts.inverse, movingInputs)
	if e != nil {
		return e
	}
	if inverseResult.Type != movingInputs[0].Type {
		return sqlstate.New(
			"42804",
			"return type of inverse transition function "+catalog.ObjectNameText(opts.inverse)+" is not "+movingInputs[0].Type.DiagnosticName(),
		)
	}
	if inverse.Strict != moving.Strict {
		return sqlstate.New("42P13", "strictness of aggregate's forward and inverse transition functions must match")
	}
	opts.definition.Functions[5], opts.definition.Functions[6] = moving.Address().ObjectID, inverse.Address().ObjectID
	opts.definition.MovingType = ids.OID(movingInputs[0].Type.ID())
	if len(opts.movingFinal.Parts) != 0 {
		finalInputs := aggregateFinalDeclarationInputs(movingInputs[0], args.declarations, args.direct, opts.definition.MovingFinalExtra)
		final, result, e := selectSupport(opts.movingFinal, finalInputs)
		if e != nil {
			return e
		}
		if final.Strict && opts.definition.MovingFinalExtra {
			return sqlstate.New("42P13", "final function with extra arguments must not be declared STRICT")
		}
		opts.definition.Functions[7], movingResult = final.Address().ObjectID, result
	}
	if movingResult.Type != aggregateResult.Type {
		return sqlstate.New(
			"42P13",
			"moving-aggregate implementation returns type "+movingResult.Type.DiagnosticName()+
				", but plain implementation returns type "+aggregateResult.Type.DiagnosticName(),
		)
	}
	if opts.definition.HasMovingInitial {
		if err = h.ValidateAggregateInitial(auth, movingInputs[0], opts.definition.MovingInitial, input); err != nil {
			return err
		}
	}
	return nil
}

// Definition strings preserve PostgreSQL's extracted external text, rather than
// evaluating an expression or resolving a TypeName-shaped seed as a real type.
func aggregateInitialText(option parser.OperatorOption) (string, error) {
	switch option.Kind {
	case parser.OperatorOptionStringArgument:
		return option.Value, nil
	case parser.OperatorOptionFloatArgument:
		return strings.TrimPrefix(option.Value, "+"), nil
	case parser.OperatorOptionIntegerArgument:
		value, err := strconv.ParseInt(option.Value, 10, 32)
		if err != nil {
			return "", err
		}
		return strconv.FormatInt(value, 10), nil
	case parser.OperatorOptionTypeArgument:
		typ := option.Type
		text := typ.Name
		if len(typ.Parts) > 0 {
			text = aggregateDefinitionName(typ.Parts)
		} else if typ.Schema != nil {
			text = typ.Schema.Text + "." + text
		}
		if len(typ.ArrayBounds) > 0 {
			text += "[]"
		}
		return text, nil
	case parser.OperatorOptionNameArgument:
		return aggregateDefinitionName(option.Reference.Parts), nil
	case parser.OperatorOptionNoneArgument:
		return "none", nil
	default:
		return "", sqlstate.New("42601", option.Name+" requires a parameter")
	}
}

func aggregateDefinitionName(parts []parser.Identifier) string {
	if len(parts) == 0 {
		return ""
	}
	if len(parts) == 1 {
		return parts[0].Text
	}
	length := len(parts) - 1
	for _, part := range parts {
		length += len(part.Text)
	}
	var text strings.Builder
	text.Grow(length)
	for i, part := range parts {
		if i != 0 {
			text.WriteByte('.')
		}
		text.WriteString(part.Text)
	}
	return text.String()
}

func aggregateOptionBoolean(option parser.OperatorOption) (bool, error) {
	if !option.HasValue {
		return true, nil
	}
	text, err := aggregateInitialText(option)
	if err == nil {
		switch strings.ToLower(text) {
		case "true", "on", "1":
			return true, nil
		case "false", "off", "0":
			return false, nil
		}
	}
	return false, sqlstate.New("42601", option.Name+" requires a Boolean value")
}

func aggregateModify(option parser.OperatorOption) (string, error) {
	text, err := aggregateInitialText(option)
	if err != nil {
		return "", err
	}
	switch text {
	case "read_only":
		return "r", nil
	case "shareable":
		return "s", nil
	case "read_write":
		return "w", nil
	}
	return "", sqlstate.New("42601", `parameter "`+option.Name+`" must be READ_ONLY, SHAREABLE, or READ_WRITE`)
}

func aggregateSpace(option parser.OperatorOption) (int32, error) {
	if option.Kind != parser.OperatorOptionIntegerArgument {
		return 0, sqlstate.New("42601", option.Name+" requires an integer value")
	}
	n, err := strconv.ParseInt(strings.TrimLeft(option.Value, "+-"), 10, 32)
	// Generic definition syntax classifies the unsigned magnitude before
	// applying its sign; out-of-range magnitudes are Float, not Integer.
	if err != nil {
		return 0, sqlstate.New("42601", option.Name+" requires an integer value")
	}
	if strings.HasPrefix(option.Value, "-") {
		n = -n
	}
	return int32(n), nil
}

func checkAggregateCreatorState(state sqltype.Usage, superuser bool) error {
	if state.Type.ID() == sqltype.Internal && !superuser {
		return sqlstate.New("42P13", "aggregate transition data type cannot be internal")
	}
	return nil
}
