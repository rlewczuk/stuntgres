package routine

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ddl"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/proc"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

// StageCreateFunction stages a routine declaration and conditionally validates
// its body. Standard SQL analysis and declaration admission are unconditional.
func StageCreateFunction(h DDLHost, auth ddl.Authority, s *parser.CreateFunction, input sqltype.InputEnvironment) error {
	ns, auth, err := h.CreationNamespace(auth, s.Name)
	if err != nil {
		return err
	}
	if err = h.CheckCreateIn(auth, ns); err != nil {
		return err
	}
	language, execution, err := admitFunctionLanguage(h, auth, s)
	if err != nil {
		return err
	}
	transforms, transformTypes, err := admitRoutineTransforms(h, auth, s, language)
	if err != nil {
		return err
	}
	bodyKind := proc.SQLBody
	if execution == catalog.PLpgSQLLanguage {
		bodyKind = proc.PLpgSQLBody
	} else if execution == catalog.HostLanguage {
		bodyKind = proc.HostBody
	}
	arguments := s.Arguments
	if s.TableResult != nil {
		arguments = append(append([]parser.RoutineParameter(nil), arguments...), s.TableResult...)
	}
	formals := make([]proc.Formal, len(arguments))
	// The result type has an empty formal mode.
	resolve := func(raw parser.TypeName, formalMode string) (sqltype.Usage, error) {
		setof := raw.Setof
		raw.Setof = false
		id, err := h.ResolveRegtype(auth, raw)
		if err != nil {
			var diagnostic *sqlstate.Error
			if !s.Procedure && errors.As(err, &diagnostic) && diagnostic.Code == "42704" {
				// Parsed declaration types have SQL source coordinates and use
				// declaration spelling, not regtype text-input diagnostics.
				return sqltype.Usage{}, expr.ErrorAt("42704", "type "+writtenRoutineTypeName(raw)+" does not exist", raw.Pos)
			}
			return sqltype.Usage{}, err
		}
		if err = checkOperatorArgumentUsage(h, auth, id); err != nil {
			return sqltype.Usage{}, err
		}
		typ, ok := h.DefinitionType(auth, sqltype.ID(id))
		if bodyKind != proc.SQLBody && !s.Procedure && typ != nil && typ.BaseType().IsComposite() {
			rowInput := formalMode == "i" && !setof && typ.IsComposite()
			setResult := formalMode == "" && setof
			if bodyKind != proc.PLpgSQLBody || (!rowInput && !setResult) {
				return sqltype.Usage{}, expr.ErrorAt("0A000", "SQL functions require concrete scalar types", raw.Pos)
			}
		}
		if !ok || !typ.Concrete() && !sqltype.IsPseudo(typ.ID()) {
			return sqltype.Usage{}, expr.ErrorAt("0A000", "SQL functions require concrete types", raw.Pos)
		}
		return typ.Usage(), nil
	}
	for i, arg := range arguments {
		if s.Procedure && arg.Type.Setof {
			return expr.ErrorAt("42P13", "procedures cannot accept set arguments", arg.Pos)
		}
		mode := "i"
		switch arg.Mode {
		case parser.GrantRoutineArgumentModeOut:
			mode = "o"
		case parser.GrantRoutineArgumentModeInOut:
			mode = "b"
		case parser.GrantRoutineArgumentModeVariadic:
			mode = "v"
		case parser.GrantRoutineArgumentModeTable:
			mode = "t"
		}
		usage, failure := resolve(arg.Type, mode)
		if failure != nil {
			return failure
		}
		formals[i] = proc.Formal{Mode: mode, Name: arg.Name.Text, Usage: usage, Position: arg.Pos, HasDefault: arg.Default != nil}
	}
	layout := &proc.Definition{Procedure: s.Procedure}
	if err = layout.SetFormals(formals); err != nil {
		return err
	}
	inputs, names := layout.Inputs, layout.Names
	signature := make([]string, len(inputs))
	for i, input := range inputs {
		signature[i] = strconv.FormatUint(uint64(input.Type.ID()), 10)
	}
	resultSyntax := s.Result
	var result sqltype.Usage
	if s.Procedure && len(layout.OutputFormals) == 0 {
		resultSyntax = parser.TypeName{Name: "void"}
	} else if len(layout.OutputFormals) > 0 {
		if layout.DerivedResult() {
			if s.ResultSpecified && s.TableResult == nil {
				explicit := resultSyntax
				explicit.Setof = false
				id, failure := h.ResolveRegtype(auth, explicit)
				if failure != nil {
					return failure
				}
				if id != 2249 {
					return sqlstate.New("42P13", "function result type must be record because of OUT parameters")
				}
				if failure := checkOperatorArgumentUsage(h, auth, id); failure != nil {
					return failure
				}
			}
			shape, failure := layout.OutputTuple()
			if failure != nil {
				return failure
			}
			result = shape.Usage()
		} else {
			result = formals[layout.OutputFormals[0]].Usage
			if s.ResultSpecified && s.TableResult == nil {
				explicit, failure := resolve(resultSyntax, "")
				if failure != nil {
					return failure
				}
				if explicit.Type != result.Type {
					return sqlstate.New("42P13", "function result type must be "+result.Type.DiagnosticName()+" because of OUT parameters")
				}
			}
		}
	} else if !s.ResultSpecified {
		return sqlstate.New("42P13", "function result type must be specified")
	}
	if result.Type == nil {
		result, err = resolve(resultSyntax, "")
		if err != nil {
			return err
		}
	}
	layout.Result, layout.ReturnsSet, layout.TableResult = result, s.Result.Setof, s.TableResult != nil
	name := s.Name.Parts[len(s.Name.Parts)-1].Text
	d := &catalog.Procedure{
		ObjectAddress:   ids.ObjectAddress{ClassID: ids.ProcedureClassID},
		ObjectNamespace: ns.Address,
		ObjectName:      name,
		Signature:       catalog.ProcedureSignature(strings.Join(signature, ",")),
		RoutineKind:     catalog.FunctionRoutine,
		Result:          ids.OID(result.Type.ID()),
		Owner:           h.AccessView(auth).State.CurrentUser,
		Volatility:      expr.Volatile,
	}
	d.Transforms, d.Display.TransformTypes = transforms, transformTypes
	d.Parallel, d.Cost = 'u', 100
	if execution == catalog.ExternalLanguage {
		d.Cost = 1
	}
	if layout.ReturnsSet {
		d.Rows = 1000
	}
	d.Language = language.Address()
	if s.Procedure {
		d.RoutineKind = catalog.ProcedureRoutine
	}
	outputs := []sqltype.Usage{result}
	for _, index := range layout.OutputFormals {
		outputs = append(outputs, formals[index].Usage)
	}
	if err = proc.ValidatePseudoResultSafety(inputs, outputs); err != nil {
		return err
	}
	var previous *catalog.Procedure
	var replacementSource catalog.Read
	if address := h.DefinitionLookup(auth, catalog.DescriptorNameKey(d)); address != (ids.ObjectAddress{}) {
		if !s.Replace {
			return sqlstate.New("42723", fmt.Sprintf("function %q already exists with same argument types", name))
		}
		previous, _ = h.AccessView(auth).Catalog.Get(address).(*catalog.Procedure)
		if previous == nil {
			return fmt.Errorf("stuntgres: existing function definition has no descriptor")
		}
		if err := ddl.Check(h, auth, access.Requirement{Object: ddl.ObjectRef(h, auth, address), OwnerOnly: true}); err != nil {
			return err
		}
		if err := catalog.CheckRoutineReplacementKind(previous, d.RoutineKind); err != nil {
			return err
		}
		if err := checkFunctionReplacement(h, auth, previous, d.Result, layout); err != nil {
			return err
		}
		// A compatible OUT tuple keeps its exact declaration-owned result
		// generation. Stored field consumers retain that Usage; replacement
		// changes executable code, not the already-checked output contract.
		if previous.RoutineDefinition().DerivedResult() {
			result = previous.RoutineDefinition().Result
			layout.Result, outputs[0] = result, result
		}
		d.ObjectAddress, d.Owner, d.ACL, d.Extension = previous.Address(), previous.Owner, previous.ACL, previous.Extension
	}
	if err = normalizeRoutineAttributes(h, auth, d, s.Attributes, layout.ReturnsSet); err != nil {
		return err
	}
	validateBody, err := h.ValidateRoutineConfiguration(d)
	if err != nil {
		return err
	}
	if execution == catalog.ExternalLanguage {
		return stageSepgsqlFunction(h, auth, s, d, layout, previous, language)
	}
	if execution == catalog.HostLanguage {
		if layout.ReturnsSet || layout.TableResult || (!s.Procedure && len(layout.OutputFormals) != 0) || (s.Procedure && len(layout.OutputFormals) != 1) {
			return sqlstate.New("0A000", "host routines require a scalar result or one scalar procedure output")
		}
		for _, formal := range layout.Formals {
			if formal.Mode != "i" && !(s.Procedure && (formal.Mode == "o" || formal.Mode == "b")) {
				return sqlstate.New("0A000", "host routines require ordinary scalar arguments")
			}
		}
		program := language.Host.Program(s.Body)
		if program == nil {
			return fmt.Errorf("stuntgres: host program %q is not registered", s.Body)
		}
		hostResult := catalog.HostResultUsage(layout)
		if program.InputCount() != len(inputs) || program.ResultType() != catalog.HostLogicalType(hostResult.Type) {
			return fmt.Errorf("stuntgres: incompatible host program result/signature/direction")
		}
		for i, usage := range inputs {
			if program.InputType(i) != catalog.HostLogicalType(usage.Type) {
				return fmt.Errorf("stuntgres: incompatible host program input/signature/direction")
			}
		}
		layout.Kind, layout.Source, layout.Name = proc.HostBody, s.Body, name
		if err = h.MaterializeHostConversions(); err != nil {
			return err
		}
		d.Host, err = catalog.ResolveHostRoutine(h.StageRead(), layout, program, language.Address(), d.Transforms)
		if err != nil {
			return err
		}
		d.Display.Language, d.Display.Source = catalog.GoRoutineLanguage, s.Body
		if previous == nil {
			oid, failure := h.AllocateOID()
			if failure != nil {
				return failure
			}
			d.ObjectAddress.ObjectID = oid
			d.ACL = h.CreationACL(d.Owner, d.Namespace(), authorization.DefaultRoutines)
		}
		d.ObjectRevision, err = h.Revision()
		if err != nil {
			return err
		}
		if err = h.BindSQLDefaults(auth, d, arguments, input); err != nil {
			return err
		}
		if previous == nil {
			err = h.Stage().Create(d)
		} else {
			replacementSource = h.StageRead()
			err = h.Stage().Replace(d)
		}
		if err != nil {
			return err
		}
		ddl.RecordCommand(h.Stage(), session.StatementTraits(s).ModifyingTag(), d.Address())
		if previous != nil && !s.Procedure {
			return h.RefreshStoredRoutineConsumers(replacementSource, previous, d)
		}
		return nil
	}
	// Language validation follows replacement authority and compatibility.
	// Catalog result safety above remains unconditional.
	if bodyKind == proc.PLpgSQLBody {
		if language.Validator != (ids.ObjectAddress{}) {
			if err = proc.ValidatePLSignature(inputs, outputs, formals, name, s.Procedure); err != nil {
				return err
			}
		}
	} else if err = proc.ValidatePseudoLanguageSignature(inputs, outputs, formals, bodyKind, s.Standard != nil); err != nil {
		return err
	}
	var definition *proc.Definition
	if bodyKind == proc.PLpgSQLBody {
		var syntax *parser.PLBlock
		if validateBody && language.Validator != (ids.ObjectAddress{}) {
			policy := proc.PLReturnPolicy(result, len(layout.OutputFormals), s.Procedure)
			policy.ForbidStaticReturnQuery = !layout.ReturnsSet
			syntax, err = parser.ParsePLpgSQL(s.Body, policy)
		}
		invocation := proc.OrdinaryInvocation
		if result.Type.ID() == sqltype.Trigger {
			invocation = proc.DMLTriggerInvocation
		}
		if result.Type.ID() == sqltype.EventTrigger {
			invocation = proc.EventTriggerInvocation
		}
		definition = &proc.Definition{
			Kind:       proc.PLpgSQLBody,
			Invocation: invocation,
			Source:     s.Body,
			Position:   s.BodyPos,
			Inputs:     inputs,
			Result:     result,
			PLSyntax:   syntax,
		}
	} else if validateBody && s.Standard == nil {
		definition, err = proc.New(s.Body, s.BodyPos, inputs, result)
	} else {
		definition, err = proc.NewSource(s.Body, s.BodyPos, inputs, result)
	}
	if err != nil && bodyKind == proc.PLpgSQLBody {
		return parser.PLBodyError(err, s.BodyPos)
	}
	if err != nil {
		var diagnostic *sqlstate.Error
		if errors.As(err, &diagnostic) && (diagnostic.Code == "42601" || diagnostic.Code == "42P02") {
			copy := *diagnostic
			// BodyPos retains the actual quote delimiter's content origin.
			if n, parseErr := strconv.Atoi(copy.Position); parseErr == nil {
				copy.Position = strconv.Itoa(s.BodyPos.Character + n)
			}
			return &copy
		}
		return err
	}
	d.SQL = definition
	d.Display.Language, d.Display.Source = catalog.SQLRoutineLanguage, definition.Source
	if bodyKind == proc.PLpgSQLBody {
		d.Display.Language = catalog.PLpgSQLRoutineLanguage
	}
	if s.Standard != nil {
		d.Display.Source = ""
	}
	definition.Name, definition.Names = name, names
	definition.Procedure = s.Procedure
	definition.Formals, definition.InputFormals = layout.Formals, layout.InputFormals
	definition.OutputFormals, definition.FormalInputs = layout.OutputFormals, layout.FormalInputs
	definition.ReturnsSet, definition.TableResult = s.Result.Setof, s.TableResult != nil
	if s.Standard != nil {
		definition.Standard, definition.Statements = true, s.Standard
		definition.StandardReturn = s.StandardReturn
	}
	if previous == nil {
		oid, allocationErr := h.AllocateOID()
		if allocationErr != nil {
			return allocationErr
		}
		d.ObjectAddress = ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: oid}
	}
	d.ObjectRevision, err = h.Revision()
	if err != nil {
		return err
	}
	if previous == nil {
		d.ACL = h.CreationACL(d.Owner, d.Namespace(), authorization.DefaultRoutines)
	}
	// Defaults see the legitimate pre-declaration stage. The new declaration
	// becomes visible only afterwards, including to its own body validation.
	if err = h.BindSQLDefaults(auth, d, arguments, input); err != nil {
		return err
	}
	if previous == nil {
		err = h.Stage().Create(d)
	} else {
		replacementSource = h.StageRead()
		err = h.Stage().Replace(d)
	}
	if err != nil {
		return err
	}
	ddl.RecordCommand(h.Stage(), session.StatementTraits(s).ModifyingTag(), d.Address())
	err = h.BindSQLRoutine(auth, d, input, validateBody)
	var diagnostic *sqlstate.Error
	if errors.As(err, &diagnostic) && d.SQL.Kind == proc.SQLBody && !d.SQL.Standard && diagnostic.Position != "" {
		copy := *diagnostic
		if n, parseErr := strconv.Atoi(copy.Position); parseErr == nil {
			copy.Position = strconv.Itoa(s.BodyPos.Character + n)
		}
		copy.Context = ""
		return &copy
	}
	if err != nil {
		return err
	}
	if previous != nil && !s.Procedure {
		return h.RefreshStoredRoutineConsumers(replacementSource, previous, d)
	}
	return nil
}
