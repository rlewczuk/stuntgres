package proc

import (
	"fmt"
	"maps"
	"strconv"
	"strings"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
	"unicode/utf8"
)

// PLProgram contains no evaluator, catalog handle or invocation values. Slots
// identify lexical variables; aliases always identify the original slot.
type PLProgram struct {
	Root        *PLBlock
	Syntax      *parser.PLBlock
	Variables   []PLVariable
	FormalCount int
	Function    string
	Procedure   bool
	SearchCount int
	Invocation  InvocationKind
	FoundSlot   int
	Source      string
}
type PLVariable struct {
	Name                      string
	Usage                     sqltype.Usage
	Constant, NotNull, Record bool
	InheritInputCollation     bool
	Role                      plSlotRole
	Cursor                    *plCursorRecipe
}
type PLBlock struct {
	Syntax        *parser.PLBlock
	Control       *plControl
	Label         string
	FunctionScope bool // Implicit FOUND overlay; Bindings remains the canonical formal namespace.
	Bindings      map[string]int
	Declarations  []plInitializer
	Statements    []PLInstruction
	HandlerScope  *PLBlock
	Handlers      []PLHandler
}

// Control is an immutable, acyclic owner token. Targets retain identity without
// retaining an enclosing instruction/block graph or any invocation state.
type plControl struct {
	ID   int
	Loop bool
}
type PLCondition struct {
	Codes  []string
	Others bool
}
type PLHandler struct {
	Syntax     *parser.PLHandler
	Conditions []PLCondition
	Statements []PLInstruction
}
type plInitializer struct {
	Slot       int
	Start      parser.Position
	End        parser.Position
	Delimiter  parser.Position
	Expression parser.Expr
	Query      *parser.Select
	Scope      *PLBlock
}
type PLTarget struct {
	Slot  int
	Steps []parser.TargetStep
}
type PLInstruction struct {
	Syntax      *parser.PLStatement
	Query       *parser.Select
	Block       *PLBlock
	Target      PLTarget
	If          *plConditional
	Case        *plConditional
	Cursor      *PLCursorInstruction
	Loop        *PLBlock
	While       *plWhile
	Transfer    *plControl
	QueryLoop   *plQueryLoop
	Foreach     *plForeach
	IntegerFor  *plIntegerFor
	Raise       *plRaise
	Assert      *plAssert
	Into        *plInto
	SQL         *plsql
	Dynamic     *plDynamic
	Transaction *parser.PLTransaction
	Diagnostics *plDiagnostics
	ReturnNext  *plReturnNext
}

// plReturnNext reads either the routine's output formals or a whole row variable.
type plReturnNext struct {
	Outputs bool
	Slot    int
}
type plWhile struct {
	Condition *parser.Select
	Body      *PLBlock
}
type plQueryLoop struct {
	Targets  []PLTarget
	WholeRow bool
	Query    parser.Statement
	Body     *PLBlock
}
type plForeach struct {
	Targets        []PLTarget
	Query          *parser.Select
	Slice          int
	SliceSpecified bool
	SlicePos       parser.Position
	Body           *PLBlock
}
type plInto struct {
	Query   parser.Statement
	Targets []PLTarget
	Strict  bool
}

type plsql struct {
	Kind  parser.PLSQLKind
	Query parser.Statement
}

type plDynamic struct {
	ReturnQuery bool
	Command     *parser.Select
	Using       []*parser.Select
	Targets     []PLTarget
	Strict      bool
}
type plDiagnostics struct {
	Stacked     bool
	Assignments []plDiagnosticAssignment
}
type plDiagnosticAssignment struct {
	Target PLTarget
	Item   parser.PLDiagnosticItem
}
type plIntegerFor struct {
	Lower, Upper, Step *parser.Select
	Counter            int
	Name               string
	Reverse            bool
	Body               *PLBlock
}
type plConditional struct {
	Search     *parser.Select
	HasElse    bool
	SearchSlot int
	SearchName string
	Arms       []plBranch
	Else       []PLInstruction
}
type plBranch struct {
	Query      *parser.Select
	Statements []PLInstruction
	// DiagnosticQuery describes PG's private IN expression, not executable SQL.
	DiagnosticQuery    string
	OperatorPosition   parser.Position
	DiagnosticOperator int
	DiagnosticItems    int
}

const plSearchPrefix = "\x00case:"

func PLSearchName(slot int) string { return plSearchPrefix + strconv.Itoa(slot) }

// Synthetic operator coordinates are strictly beyond body EOF. Only the CASE
// diagnostic mapper consumes them; query and source-span origins remain real.
func plSearchOperatorPosition(source string, slot int) parser.Position {
	return parser.Position{Offset: len(source) + 2 + slot, Character: utf8.RuneCountInString(source) + 2 + slot}
}

func (p *PLProgram) SearchSlot(name string) (int, bool) {
	if !strings.HasPrefix(name, plSearchPrefix) {
		return 0, false
	}
	suffix := strings.TrimPrefix(name, plSearchPrefix)
	if suffix == "" || len(suffix) > 1 && suffix[0] == '0' {
		return 0, false
	}
	for _, digit := range suffix {
		if digit < '0' || digit > '9' {
			return 0, false
		}
	}
	slot, err := strconv.Atoi(suffix)
	return slot, err == nil && slot >= 0 && slot < p.SearchCount
}

func PLReturnPolicy(result sqltype.Usage, outputs int, procedure bool) parser.PLReturnPolicy {
	switch {
	case procedure:
		return parser.PLReturnPolicy{Code: "42601", Message: "RETURN cannot have a parameter in a procedure"}
	case outputs != 0:
		return parser.PLReturnPolicy{Code: "42804", Message: "RETURN cannot have a parameter in function with OUT parameters"}
	case result.Type != nil && (result.Type.ID() == sqltype.Void || result.Type.ID() == sqltype.EventTrigger):
		return parser.PLReturnPolicy{Code: "42804", Message: "RETURN cannot have a parameter in function returning void"}
	default:
		return parser.PLReturnPolicy{}
	}
}

type plTypeResolver func(parser.PLType) (sqltype.Usage, bool, error)
type PLCollationResolver func(sqltype.Usage, *parser.ObjectName) (sqltype.Usage, error)

// plCompiler is one CompilePL call: the program being built, the definition it is compiled
// from, the diagnostic datums recorded in source order and the next control number.
type plCompiler struct {
	p            *PLProgram
	definition   *Definition
	procedure    bool
	returnPolicy parser.PLReturnPolicy
	diagnostics  *plDiagnosticDatums
	nextControl  int
}

// plResolvers are the declaration resolvers of one CompilePL call. They travel by value: stored in
// plCompiler, whose diagnostic datums escape, they would escape with it and move the caller's closures to the heap.
type plResolvers struct {
	collate PLCollationResolver
	resolve plTypeResolver
}

func CompilePL(definition *Definition, syntax *parser.PLBlock, procedure bool, collate PLCollationResolver, resolve plTypeResolver) (*PLProgram, error) {
	if resolve == nil || collate == nil {
		return nil, fmt.Errorf("stuntgres: missing PL declaration resolver")
	}
	p := &PLProgram{Syntax: syntax, FormalCount: len(definition.Formals), Function: definition.Name, Procedure: procedure, Source: definition.Source}
	returnPolicy := PLReturnPolicy(definition.Result, len(definition.OutputFormals), procedure)
	if definition.ReturnsSet {
		returnPolicy = parser.PLReturnPolicy{Code: "42804", Message: "RETURN cannot have a parameter in function returning set"}
	}
	var diagnostics plDiagnosticDatums
	outer := &PLBlock{Label: definition.Name, Bindings: make(map[string]int), FunctionScope: true, Control: &plControl{ID: 1}}
	p.Root = outer
	if definition.Invocation != OrdinaryInvocation {
		if procedure || len(definition.Formals) != 0 || definition.Result.Type == nil {
			return nil, fmt.Errorf("stuntgres: invalid PL trigger declaration")
		}
		var variables []PLVariable
		var err error
		switch definition.Invocation {
		case DMLTriggerInvocation:
			if definition.Result.Type.ID() != sqltype.Trigger {
				return nil, fmt.Errorf("stuntgres: invalid DML trigger result")
			}
			variables, err = triggerVariables(resolve)
		case EventTriggerInvocation:
			if definition.Result.Type.ID() != sqltype.EventTrigger {
				return nil, fmt.Errorf("stuntgres: invalid event trigger result")
			}
			variables, err = eventTriggerVariables(resolve)
		default:
			return nil, fmt.Errorf("stuntgres: invalid PL invocation kind")
		}
		if err != nil {
			return nil, err
		}
		p.Invocation = definition.Invocation
		p.Variables = variables
		for i, v := range variables {
			outer.Bindings[v.Name] = i
		}
	}
	for i, f := range definition.Formals {
		p.Variables = append(
			p.Variables,
			PLVariable{
				Name:                  f.Name,
				Usage:                 f.Usage,
				Record:                f.Usage.Type.ID() == sqltype.Record,
				InheritInputCollation: f.Usage.Collation.ID != 0 || sqltype.PolymorphicFamily(f.Usage.Type.ID()) != 0,
			},
		)
		for _, name := range [2]string{"$" + strconv.Itoa(i+1), f.Name} {
			if name == "" {
				continue
			}
			if _, exists := outer.Bindings[name]; exists {
				return nil, &sqlstate.Error{
					Severity:            "ERROR",
					SeverityUnlocalized: "ERROR",
					Code:                "42P13",
					Message:             fmt.Sprintf("parameter name %q used more than once", name),
					Context:             fmt.Sprintf("compilation of PL/pgSQL function %q near line 1", definition.Name),
				}
			}
			outer.Bindings[name] = i
		}
	}
	if len(definition.OutputFormals) == 0 && (definition.PolymorphicResult || sqltype.PolymorphicFamily(definition.Result.Type.ID()) != 0) {
		outer.Bindings["$0"] = len(p.Variables)
		p.Variables = append(p.Variables, PLVariable{Name: "$0", Usage: definition.Result, InheritInputCollation: true})
	}
	found, record, err := resolve(parser.PLType{Type: parser.TypeName{Name: "bool", Schema: &parser.Identifier{Text: "pg_catalog"}}})
	if err != nil {
		return nil, err
	}
	if record || found.Type == nil || found.Type.ID() != sqltype.Bool {
		return nil, fmt.Errorf("stuntgres: missing PL FOUND boolean type")
	}
	p.FoundSlot = len(p.Variables)
	p.Variables = append(p.Variables, PLVariable{Name: "found", Usage: found, Role: PLFoundSlot})
	nextControl := 2
	c := plCompiler{
		p:            p,
		definition:   definition,
		procedure:    procedure,
		returnPolicy: returnPolicy,
		diagnostics:  &diagnostics,
		nextControl:  nextControl,
	}
	r := plResolvers{collate: collate, resolve: resolve}
	root, err := c.compileBlock(r, syntax, []*PLBlock{outer})
	if err != nil {
		return nil, err
	}
	// Function formals retain their implicit outer label for expression lookup.
	outer.Statements = []PLInstruction{{Block: root}}
	return p, nil
}

// compileBlock compiles a block: its control, declarations, statements and exception handlers.
func (c *plCompiler) compileBlock(r plResolvers, raw *parser.PLBlock, scopes []*PLBlock, initial ...map[string]int) (*PLBlock, error) {
	block := &PLBlock{Syntax: raw, Label: raw.Label.Text, Bindings: make(map[string]int), Control: &plControl{ID: c.nextControl, Loop: raw.IsLoop}}
	if len(initial) != 0 {
		maps.Copy(block.Bindings, initial[0])
	}
	c.nextControl++
	scopes = append(scopes, block)
	if err := c.compileDeclarations(r, raw, scopes, block); err != nil {
		return nil, err
	}
	var err error
	block.Statements, err = c.compileStatements(r, raw.Statements, scopes)
	if err != nil {
		return nil, err
	}
	if len(raw.Handlers) != 0 {
		if err := c.compileHandlers(r, raw, scopes, block); err != nil {
			return nil, err
		}
	}
	return block, nil
}

// compileDeclarations compiles the declarations of a block into its bindings, variables and
// initializers, in order.
func (c *plCompiler) compileDeclarations(r plResolvers, raw *parser.PLBlock, scopes []*PLBlock, block *PLBlock) error {
	for _, decl := range raw.Declarations {
		if _, exists := block.Bindings[decl.Name.Text]; exists {
			return parser.PLPositionError("42601", fmt.Sprintf("duplicate declaration at or near %q", decl.Name.Text), decl.Name.Pos)
		}
		if decl.Cursor != nil {
			if err := c.p.compileCursorDeclaration(decl, block, scopes, r.collate, r.resolve, c.diagnostics); err != nil {
				return err
			}
			continue
		}
		if decl.Alias != nil {
			target, err := c.p.ResolveTarget(decl.Alias, scopes)
			if err != nil {
				return err
			}
			if len(target.Steps) != 0 {
				return parser.PLPositionError("42601", "alias must identify a variable", decl.Name.Pos)
			}
			block.Bindings[decl.Name.Text] = target.Slot
			continue
		}
		usage, record, inherit, err := c.p.resolvePLVariableType(decl, scopes, r.collate, r.resolve)
		if err != nil {
			return err
		}
		if decl.NotNull && decl.Default == nil {
			return parser.PLPositionError(
				"22004",
				fmt.Sprintf("variable %q must have a default value, since it's declared NOT NULL", decl.Name.Text),
				decl.NotNullPos,
			)
		}
		slot := len(c.p.Variables)
		c.p.Variables = append(
			c.p.Variables,
			PLVariable{Name: decl.Name.Text, Usage: usage, Constant: decl.Constant, NotNull: decl.NotNull, Record: record, InheritInputCollation: inherit},
		)
		var initializerScope *PLBlock
		if decl.Default != nil {
			initializerScope = &PLBlock{Label: block.Label, Bindings: maps.Clone(block.Bindings)}
		}
		if err := c.diagnostics.expression(c.p, c.definition.Source, decl.DefaultStart, decl.DefaultEnd, scopes); err != nil {
			return err
		}
		block.Bindings[decl.Name.Text] = slot
		block.Declarations = append(
			block.Declarations,
			plInitializer{
				Slot:       slot,
				Expression: decl.Default,
				Start:      decl.DefaultStart,
				End:        decl.DefaultEnd,
				Delimiter:  decl.DefaultDelimiter,
				Query:      plExpressionQuery(decl.Default),
				Scope:      initializerScope,
			},
		)
	}
	return nil
}

// compileHandlers compiles the exception handlers of a block with their SQLSTATE and SQLERRM
// variables.
func (c *plCompiler) compileHandlers(r plResolvers, raw *parser.PLBlock, scopes []*PLBlock, block *PLBlock) error {
	usage, record, err := r.resolve(parser.PLType{Type: parser.TypeName{Name: "text"}})
	if err != nil {
		return err
	}
	if record {
		return fmt.Errorf("stuntgres: exception intrinsic requires TEXT")
	}
	block.HandlerScope = &PLBlock{Bindings: make(map[string]int, 2)}
	for _, name := range []string{"sqlstate", "sqlerrm"} {
		block.HandlerScope.Bindings[name] = len(c.p.Variables)
		c.p.Variables = append(c.p.Variables, PLVariable{Name: name, Usage: usage, Constant: true})
	}
	handlerScopes := append(scopes, block.HandlerScope)
	for i := range raw.Handlers {
		rawHandler := &raw.Handlers[i]
		handler := PLHandler{Syntax: rawHandler}
		for _, rawCondition := range rawHandler.Conditions {
			condition, err := compilePLCondition(rawCondition)
			if err != nil {
				return &sqlstate.Error{
					Severity:            "ERROR",
					SeverityUnlocalized: "ERROR",
					Code:                "42704",
					Message:             fmt.Sprintf("unrecognized exception condition %q", rawCondition.Name.Text),
					Context: fmt.Sprintf(
						"compilation of PL/pgSQL function %q near line %d",
						c.definition.Name,
						strings.Count(c.definition.Source[:rawCondition.Pos.Offset], "\n")+1,
					),
				}
			}
			handler.Conditions = append(handler.Conditions, condition)
		}
		handler.Statements, err = c.compileStatements(r, rawHandler.Statements, handlerScopes)
		if err != nil {
			return err
		}
		block.Handlers = append(block.Handlers, handler)
	}
	return nil
}

// compileStatements compiles a statement list into instructions in order.
func (c *plCompiler) compileStatements(r plResolvers, raw []parser.PLStatement, scopes []*PLBlock) ([]PLInstruction, error) {
	instructions := make([]PLInstruction, 0, len(raw))
	for i := range raw {
		statement := &raw[i]
		instruction := PLInstruction{Syntax: statement, Query: plExpressionQuery(statement.Expression)}
		if err := c.diagnostics.target(c.p, c.definition.Source, statement, scopes); err != nil {
			return nil, err
		}
		if err := c.diagnostics.expression(c.p, c.definition.Source, statement.ExpressionStart, statement.ExpressionEnd, scopes); err != nil {
			return nil, err
		}
		var err error
		switch {
		case statement.Transaction != nil:
			value := *statement.Transaction
			instruction.Transaction = &value
		case statement.Dynamic != nil:
			instruction.Dynamic, err = c.p.compileDynamic(c.definition, statement, scopes)
			if err == nil {
				err = c.diagnostics.dynamic(c.p, c.definition.Source, statement.Dynamic, instruction.Dynamic, scopes)
			}
		case statement.Diagnostics != nil:
			instruction.Diagnostics, err = c.p.compileDiagnostics(statement.Diagnostics, scopes)
			if err == nil {
				err = c.diagnostics.diagnostics(c.p, c.definition.Source, statement.Diagnostics, scopes)
			}
		case statement.SQL != nil:
			if statement.SQL.Kind == parser.PLReturnQuerySQL && !c.definition.ReturnsSet {
				return nil, parser.PLPositionError("42804", "cannot use RETURN QUERY in a non-SETOF function", statement.Pos)
			}
			instruction.SQL = &plsql{Kind: statement.SQL.Kind, Query: statement.SQL.Query}
			err = c.diagnostics.expression(c.p, c.definition.Source, statement.SQL.Start, statement.SQL.End, scopes)
		case statement.Into != nil:
			instruction.Into, err = c.p.compileInto(statement.Into, scopes)
			if err == nil {
				err = c.diagnostics.into(c.p, c.definition.Source, statement.Into, instruction.Into, scopes)
			}
		case statement.Raise != nil:
			instruction.Raise, err = c.p.compileRaise(statement.Raise, statement.Pos)
			if err == nil {
				for _, operand := range statement.Raise.Arguments {
					if err = c.diagnostics.expression(c.p, c.definition.Source, operand.Start, operand.End, scopes); err != nil {
						break
					}
				}
			}
			if err == nil {
				for _, option := range statement.Raise.Options {
					if err = c.diagnostics.expression(c.p, c.definition.Source, option.Value.Start, option.Value.End, scopes); err != nil {
						break
					}
				}
			}
		case statement.Assert != nil:
			rawAssert := statement.Assert
			instruction.Assert = &plAssert{Condition: plExpressionQuery(rawAssert.Condition.Expression), Message: plExpressionQuery(rawAssert.Message.Expression)}
			err = c.diagnostics.expression(c.p, c.definition.Source, rawAssert.Condition.Start, rawAssert.Condition.End, scopes)
			if err == nil {
				err = c.diagnostics.expression(c.p, c.definition.Source, rawAssert.Message.Start, rawAssert.Message.End, scopes)
			}
		case statement.IntegerFor != nil:
			instruction.IntegerFor, err = c.compileIntegerFor(r, statement.IntegerFor, scopes)
		case statement.Foreach != nil:
			instruction.Foreach, err = c.compileForeach(r, statement.Foreach, scopes)
		case c.p.useCursorStatement(statement, scopes):
			instruction.Cursor, err = c.compileCursorStatement(r, statement, scopes)
		case statement.QueryLoop != nil:
			instruction.QueryLoop, err = c.compileQueryLoop(r, statement.Pos, statement.QueryLoop, scopes)
		case statement.Loop != nil:
			instruction.Loop, err = c.compileBlock(r, statement.Loop, scopes)
		case statement.While != nil:
			rawLoop := statement.While
			if err := c.diagnostics.expression(c.p, c.definition.Source, rawLoop.Condition.Start, rawLoop.Condition.End, scopes); err != nil {
				return nil, err
			}
			body, bodyErr := c.compileBlock(r, rawLoop.Body, scopes)
			if bodyErr != nil {
				return nil, bodyErr
			}
			instruction.While = &plWhile{Condition: plOperandQuery(rawLoop.Condition), Body: body}
		case statement.Transfer != nil:
			instruction.Transfer, err = resolvePLControl(statement.Transfer, statement.Pos, scopes)
			if statement.Transfer.Alias.Text != "" && instruction.Query != nil {
				instruction.Query.Labels = []parser.Identifier{statement.Transfer.Alias}
			}
		case statement.Block != nil:
			instruction.Block, err = c.compileBlock(r, statement.Block, scopes)
		case statement.If != nil:
			instruction.If, err = c.compileConditional(r, statement.If, false, scopes)
		case statement.Case != nil:
			instruction.Case, err = c.compileConditional(r, statement.Case, statement.Case.Search.Expression != nil, scopes)
		case statement.Rethrow:
		case statement.ReturnNext != nil:
			instruction.ReturnNext, err = c.compileReturnNext(statement, scopes)
		case statement.Return:
			err = c.checkReturn(statement)
		default:
			instruction.Target, err = c.p.ResolveTarget(statement.Target, scopes)
			if err != nil {
				return nil, plUnknownTargetError(statement.Target, err)
			} else if c.p.Variables[instruction.Target.Slot].Constant {
				err = parser.PLPositionError("22005", fmt.Sprintf("variable %q is declared CONSTANT", c.p.Variables[instruction.Target.Slot].Name), statement.Pos)
			} else if head := statement.InvalidAssignmentHead(); head != "" {
				err = parser.PLPositionError("42601", fmt.Sprintf("syntax error at or near %q", head), statement.Pos)
			}
		}
		if err != nil {
			return nil, err
		}
		instructions = append(instructions, instruction)
	}
	return instructions, nil
}

// compileIntegerFor compiles an integer FOR loop: its counter variable, bounds and body.
func (c *plCompiler) compileIntegerFor(r plResolvers, rawLoop *parser.PLIntegerFor, scopes []*PLBlock) (*plIntegerFor, error) {
	name, nameErr := c.p.integerForTarget(rawLoop, scopes)
	if nameErr != nil {
		return nil, nameErr
	}
	if err := c.diagnostics.integerFor(c.p, c.definition.Source, rawLoop, scopes); err != nil {
		return nil, err
	}
	usage, record, typeErr := r.resolve(parser.PLType{Type: parser.TypeName{Name: "int4", Schema: &parser.Identifier{Text: "pg_catalog"}}})
	if typeErr != nil {
		return nil, typeErr
	}
	if record || !usage.Valid() || usage.Type.ID() != sqltype.Int4 {
		return nil, fmt.Errorf("stuntgres: missing integer FOR type")
	}
	slot := len(c.p.Variables)
	c.p.Variables = append(c.p.Variables, PLVariable{Name: name, Usage: usage, Role: PLIntegerForSlot})
	body, bodyErr := c.compileBlock(r, rawLoop.Body, scopes, map[string]int{name: slot})
	if bodyErr != nil {
		return nil, bodyErr
	}
	return &plIntegerFor{
		Lower:   plOperandQuery(rawLoop.Lower),
		Upper:   plOperandQuery(rawLoop.Upper),
		Step:    plOperandQuery(rawLoop.Step),
		Counter: slot,
		Name:    name,
		Reverse: rawLoop.Reverse,
		Body:    body,
	}, nil
}

// compileForeach compiles a FOREACH loop: its targets, array query and body.
func (c *plCompiler) compileForeach(r plResolvers, rawLoop *parser.PLForeach, scopes []*PLBlock) (*plForeach, error) {
	targets, targetErr := c.p.foreachTargets(rawLoop, scopes)
	if targetErr != nil {
		return nil, targetErr
	}
	if err := c.diagnostics.foreach(c.p, rawLoop, scopes); err != nil {
		return nil, err
	}
	body, bodyErr := c.compileBlock(r, rawLoop.Body, scopes)
	if bodyErr != nil {
		return nil, bodyErr
	}
	return &plForeach{
		Targets:        targets,
		Query:          plExpressionQuery(rawLoop.Source.Expression),
		Slice:          rawLoop.Slice,
		SliceSpecified: rawLoop.SliceSpecified,
		SlicePos:       rawLoop.SlicePos,
		Body:           body,
	}, nil
}

// useCursorStatement resolves the one ambiguous FOR source with the existing
// lexical namespace. An ordinary query or an unambiguous cursor needs no probe.
func (p *PLProgram) useCursorStatement(raw *parser.PLStatement, scopes []*PLBlock) bool {
	if raw.Cursor == nil {
		return false
	}
	if raw.QueryLoop == nil {
		return true
	}
	if !raw.QueryLoop.HasCursorAlternative(raw.Cursor) {
		return false
	}
	name, ok := raw.Cursor.Variable.(parser.ColumnExpr)
	if !ok || len(name.Name.Parts) != 1 {
		return false
	}
	return p.visibleForCursor(name.Name.Parts[0].Text, scopes) != nil
}

func (p *PLProgram) visibleForCursor(name string, scopes []*PLBlock) *PLVariable {
	names := [1]string{name}
	slot, found := p.Lookup(names[:], scopes)
	if !found || slot < 0 || slot >= len(p.Variables) {
		return nil
	}
	v := &p.Variables[slot]
	if v.Record || !v.Usage.Valid() || v.Usage.Type.ID() != sqltype.Refcursor {
		return nil
	}
	return v
}

func (p *PLProgram) queryForSourceError(rawLoop *parser.PLQueryLoop, scopes []*PLBlock) error {
	head, rejected, open := rawLoop.RejectedCursorSource()
	if head.Text != "" {
		if v := p.visibleForCursor(head.Text, scopes); v != nil {
			if err := cursorForTargetCountError(rawLoop); err != nil {
				return err
			}
			switch {
			case v.Cursor == nil:
				return parser.PLPositionError("42601", "cursor FOR loop must use a bound cursor variable", head.Pos)
			case len(v.Cursor.Arguments) == 0 && open.Character != 0:
				return parser.PLPositionError("42601", fmt.Sprintf("cursor %q has no arguments", v.Name), open)
			case len(v.Cursor.Arguments) != 0 && open.Character == 0:
				return parser.PLPositionError("42601", fmt.Sprintf("cursor %q has arguments", v.Name), rejected.Pos)
			default:
				if at, excess := rawLoop.RejectedCursorArity(p.Source, len(v.Cursor.Arguments)); at.Character != 0 {
					return plCursorArityError(v.Name, at, excess)
				}
				return rawLoop.RejectedCursorSyntax()
			}
		}
	}
	return rawLoop.NamedActualInQuery()
}

// compileQueryLoop compiles a FOR-over-query loop: its target, query and body.
func (c *plCompiler) compileQueryLoop(r plResolvers, start parser.Position, rawLoop *parser.PLQueryLoop, scopes []*PLBlock) (*plQueryLoop, error) {
	if err := c.p.queryForSourceError(rawLoop, scopes); err != nil {
		return nil, err
	}
	checked, err := c.diagnostics.queryLoop(c.p, start, rawLoop, scopes)
	if err != nil {
		return nil, err
	}
	checked.Body, err = c.compileBlock(r, rawLoop.Body, scopes)
	if err != nil {
		return nil, err
	}
	return checked, nil
}

func cursorForTargetCountError(loop *parser.PLQueryLoop) error {
	if len(loop.Targets) > 1 {
		return parser.PLPositionError("42601", "cursor FOR loop must have only one target variable", loop.Targets[0].SourcePosition())
	}
	return nil
}

// compileCursorStatement compiles a cursor statement and, for a cursor FOR loop, its record
// variable and body.
func (c *plCompiler) compileCursorStatement(r plResolvers, statement *parser.PLStatement, scopes []*PLBlock) (*PLCursorInstruction, error) {
	if loop := statement.QueryLoop; loop != nil {
		if err := cursorForTargetCountError(loop); err != nil {
			return nil, err
		}
		if statement.Cursor.LoopName.Text == "" {
			return nil, parser.PLPositionError("42601", "invalid cursor FOR loop variable", loop.Targets[0].SourcePosition())
		}
	}
	cursor, err := c.p.compileCursor(statement.Cursor, scopes, statement.Pos)
	if err != nil {
		return nil, err
	}
	if statement.QueryLoop != nil {
		if err := statement.QueryLoop.RejectedCursorSyntax(); err != nil {
			return nil, err
		}
	}
	if err := c.diagnostics.cursor(c.p, c.definition.Source, statement.Cursor, cursor, scopes); err != nil {
		return nil, err
	}
	if statement.Cursor.Loop != nil {
		loopSlot := len(c.p.Variables)
		c.p.Variables = append(c.p.Variables, PLVariable{Name: statement.Cursor.LoopName.Text, Record: true, Role: plLoopRecordSlot})
		loopScope := &PLBlock{Bindings: map[string]int{statement.Cursor.LoopName.Text: loopSlot}}
		loop, err := c.compileBlock(r, statement.Cursor.Loop, append(scopes, loopScope))
		if err != nil {
			return nil, err
		}
		loopScope.Statements = []PLInstruction{{Block: loop}}
		cursor.Loop, cursor.LoopSlot = loopScope, loopSlot
	}
	return cursor, nil
}

// checkReturn reports the error of a RETURN whose expression the result policy forbids or
// requires.
func (c *plCompiler) checkReturn(statement *parser.PLStatement) error {
	message, code := "", ""
	if statement.Expression != nil {
		message, code = c.returnPolicy.Message, c.returnPolicy.Code
	} else if !c.definition.ReturnsSet &&
		!c.procedure &&
		!c.definition.Void() &&
		c.definition.Invocation != EventTriggerInvocation &&
		len(c.definition.OutputFormals) == 0 {
		message, code = "missing expression at or near \";\"", "42601"
	}
	if message != "" {
		pos := statement.Pos
		if statement.Expression != nil {
			pos = statement.Expression.SourcePosition()
		} else {
			pos.Offset += 6
			pos.Character += 6
		}
		if c.definition.ReturnsSet && statement.Expression != nil {
			return &sqlstate.Error{
				Severity:            "ERROR",
				SeverityUnlocalized: "ERROR",
				Code:                code,
				Message:             message,
				Hint:                "Use RETURN NEXT or RETURN QUERY.",
				Position:            strconv.Itoa(pos.Character),
			}
		}
		return parser.PLPositionError(code, message, pos)
	}
	return nil
}

// compileConditional compiles an IF or CASE statement: its search, arms and ELSE list.
func (c *plCompiler) compileConditional(r plResolvers, raw *parser.PLConditional, simple bool, scopes []*PLBlock) (*plConditional, error) {
	checked := &plConditional{SearchSlot: -1, Search: plExpressionQuery(raw.Search.Expression), HasElse: raw.HasElse, Arms: make([]plBranch, len(raw.Arms))}
	if err := c.diagnostics.expression(c.p, c.definition.Source, raw.Search.Start, raw.Search.End, scopes); err != nil {
		return nil, err
	}
	var operatorPosition parser.Position
	if simple {
		checked.SearchSlot = c.p.SearchCount
		operatorPosition = plSearchOperatorPosition(c.definition.Source, checked.SearchSlot)
		c.p.SearchCount++
	}
	for i, arm := range raw.Arms {
		if len(arm.Conditions) == 0 || !simple && len(arm.Conditions) != 1 {
			return nil, parser.PLPositionError("42601", "invalid CASE condition list", raw.Search.End)
		}
		for _, condition := range arm.Conditions {
			if err := c.diagnostics.expression(c.p, c.definition.Source, condition.Start, condition.End, scopes); err != nil {
				return nil, err
			}
		}
		branch := plBranch{}
		expression := arm.Conditions[0].Expression
		if simple {
			items := make([]parser.Expr, len(arm.Conditions))
			for i, item := range arm.Conditions {
				items[i] = item.Expression
			}
			pos := expression.SourcePosition()
			left := parser.ColumnExpr{Name: parser.ObjectName{Parts: []parser.Identifier{{Text: PLSearchName(checked.SearchSlot), Pos: pos}}}, Pos: pos}
			branch.OperatorPosition = operatorPosition
			expression = parser.InListExpr{Left: left, Items: items, Pos: branch.OperatorPosition}
		}
		branch.Query = plExpressionQuery(expression)
		branch.Query.Pos = arm.Conditions[0].Expression.SourcePosition()
		var err error
		branch.Statements, err = c.compileStatements(r, arm.Statements, scopes)
		if err != nil {
			return nil, err
		}
		checked.Arms[i] = branch
	}
	var err error
	checked.Else, err = c.compileStatements(r, raw.Else, scopes)
	if err != nil {
		return nil, err
	}
	if simple {
		checked.SearchName = c.diagnostics.finishCase(len(c.p.Variables) - 1) // FOUND already has a real slot.
		prefix := "\"" + checked.SearchName + "\" IN ("
		for i, arm := range raw.Arms {
			branch := &checked.Arms[i]
			start := arm.Conditions[0].Start.Offset
			end := arm.Conditions[len(arm.Conditions)-1].End.Offset
			branch.DiagnosticQuery = prefix + c.definition.Source[start:end] + ")"
			branch.DiagnosticOperator = len(checked.SearchName) + 4
			branch.DiagnosticItems = len(prefix) + 1
		}
	}
	return checked, err
}
func plNames(name parser.ObjectName) []string {
	parts := make([]string, len(name.Parts))
	for i, p := range name.Parts {
		parts[i] = p.Text
	}
	return parts
}
func (p *PLProgram) Lookup(names []string, scopes []*PLBlock) (int, bool) {
	if len(names) == 0 {
		return 0, false
	}
	if len(names) == 1 {
		for i := len(scopes) - 1; i >= 0; i-- {
			if names[0] == "found" && scopes[i].FunctionScope {
				return p.FoundSlot, true
			}
			if slot, ok := scopes[i].Bindings[names[0]]; ok {
				return slot, true
			}
		}
	}
	if len(names) == 2 {
		for i := len(scopes) - 1; i >= 0; i-- {
			if scopes[i].Label == names[0] {
				if names[1] == "found" && scopes[i].FunctionScope {
					return p.FoundSlot, true
				}
				slot, ok := scopes[i].Bindings[names[1]]
				return slot, ok
			}
		}
	}
	return 0, false
}
func (p *PLProgram) ResolveTarget(raw parser.Expr, scopes []*PLBlock) (PLTarget, error) {
	root, steps, ok := plTargetPath(raw)
	if !ok {
		return PLTarget{}, parser.PLPositionError("42601", "invalid assignment target", raw.SourcePosition())
	}
	var names []string
	switch root := root.(type) {
	case parser.ParameterExpr:
		names = []string{"$" + strconv.Itoa(root.Number)}
	case parser.ColumnExpr:
		names = plNames(root.Name)
	}
	// A leading field can instead qualify a lexical variable by block label.
	// Resolve that longest visible root before treating any suffix as fields.
	leading := 0
	for leading < len(steps) && steps[leading].Field != nil {
		names = append(names, steps[leading].Field.Text)
		leading++
	}
	for n := len(names); n > 0; n-- {
		if slot, found := p.Lookup(names[:n], scopes); found {
			if consumed := n - (len(names) - leading); consumed >= 0 {
				return PLTarget{Slot: slot, Steps: steps[consumed:]}, nil
			}
		}
	}
	return PLTarget{}, parser.PLPositionError("42704", fmt.Sprintf("variable %q does not exist", names[0]), raw.SourcePosition())
}

func (c *plCompiler) compileReturnNext(statement *parser.PLStatement, scopes []*PLBlock) (*plReturnNext, error) {
	if !c.definition.ReturnsSet {
		return nil, parser.PLPositionError("42804", "cannot use RETURN NEXT in a non-SETOF function", statement.Pos)
	}
	next := statement.ReturnNext
	hasOutputs := len(c.definition.OutputFormals) != 0
	if next.Expression == nil {
		if !hasOutputs {
			return nil, parser.PLPositionError("42601", `missing expression at or near ";"`, next.BareTerminator)
		}
		return &plReturnNext{Outputs: true}, nil
	}
	if hasOutputs {
		return nil, parser.PLPositionError("42804", "RETURN NEXT cannot have a parameter in function with OUT parameters", next.Expression.SourcePosition())
	}
	return c.p.compileReturnNext(next.Expression, scopes)
}

func (p *PLProgram) compileReturnNext(raw parser.Expr, scopes []*PLBlock) (*plReturnNext, error) {
	target, err := p.ResolveTarget(raw, scopes)
	if err != nil {
		return nil, err
	}
	variable := p.Variables[target.Slot]
	if len(target.Steps) != 0 || (!variable.Record && !variable.Usage.Type.BaseType().IsComposite()) {
		return nil, parser.PLPositionError("42804", "RETURN NEXT requires a row variable", raw.SourcePosition())
	}
	return &plReturnNext{Slot: target.Slot}, nil
}
func plTargetPath(raw parser.Expr) (parser.Expr, []parser.TargetStep, bool) {
	switch raw := raw.(type) {
	case parser.ColumnExpr:
		if len(raw.Name.Parts) == 0 {
			return nil, nil, false
		}
		root := raw
		root.Name.Parts = raw.Name.Parts[:1]
		steps := make([]parser.TargetStep, len(raw.Name.Parts)-1)
		for i := range steps {
			steps[i].Field = &raw.Name.Parts[i+1]
		}
		return root, steps, true
	case parser.ParameterExpr:
		return raw, nil, true
	case parser.FieldExpr:
		root, steps, ok := plTargetPath(raw.Base)
		return root, append(steps, parser.TargetStep{Field: &raw.Field}), ok && !raw.Expansion
	case parser.SubscriptExpr:
		root, steps, ok := plTargetPath(raw.Base)
		for i := range raw.Subscripts {
			steps = append(steps, parser.TargetStep{Subscript: &raw.Subscripts[i]})
		}
		return root, steps, ok && len(raw.Subscripts) > 0
	default:
		return nil, nil, false
	}
}

// Field targets now retain ordered steps instead of a flattened ColumnExpr.
// Keep the same complete unknown-variable diagnostic for either representation.
func plUnknownTargetError(raw parser.Expr, fallback error) error {
	root, steps, ok := plTargetPath(raw)
	column, named := root.(parser.ColumnExpr)
	if !ok || !named {
		return fallback
	}
	names := plNames(column.Name)
	for _, step := range steps {
		if step.Field == nil {
			return fallback
		}
		names = append(names, step.Field.Text)
	}
	return parser.PLPositionError("42601", fmt.Sprintf("%q is not a known variable", strings.Join(names, ".")), raw.SourcePosition())
}

// PLFrame owns all invocation values; definitions and caller parameters remain
// immutable. Exiting a block erases only its declarations, not aliased slots.
type PLFrame struct {
	Program        *PLProgram
	Values         []sqltype.Value
	Scopes         []*PLBlock
	InputCollation sqltype.CollationRef
	handled        *sqlstate.Error
	processed      int64
	Searches       []PLSearch
}
type PLSearch struct {
	Value sqltype.Value
	Usage sqltype.Usage
}

func NewPLFrame(p *PLProgram, d *Definition, input *Frame, collation sqltype.CollationRef) *PLFrame {
	f := &PLFrame{Program: p, Values: make([]sqltype.Value, len(p.Variables)), InputCollation: collation}
	if p.SearchCount != 0 {
		f.Searches = make([]PLSearch, p.SearchCount)
	}
	for i, v := range p.Variables[:p.FormalCount] {
		if v.Record && d.ReturnsSet && len(d.OutputFormals) == 1 && i == d.OutputFormals[0] {
			// Assignment or an INOUT argument establishes this record's shape.
			continue
		}
		f.Values[i] = sqltype.Null(v.Usage.Type)
	}
	for formal, index := range d.FormalInputs {
		if index >= 0 {
			value := input.Parameters[index]
			if p.Variables[formal].Record && value.IsNull() && value.Type().IsDeferredRecord() {
				f.Values[formal] = sqltype.Value{}
			} else {
				f.Values[formal] = value.ActualRecord()
			}
		}
	}
	if slot, ok := p.Root.Bindings["$0"]; ok {
		f.Values[slot] = sqltype.Null(p.Variables[slot].Usage.Type)
	}
	f.SetFound(false)
	return f
}
func (f *PLFrame) Enter(block *PLBlock) { f.Scopes = append(f.Scopes, block) }
func (f *PLFrame) Leave(block *PLBlock) {
	for _, decl := range block.Declarations {
		if recipe := f.Program.Variables[decl.Slot].Cursor; recipe != nil {
			for _, slot := range recipe.Arguments {
				f.Values[slot] = sqltype.Value{}
			}
		}
		f.Values[decl.Slot] = sqltype.Value{}
	}
	f.Scopes = f.Scopes[:len(f.Scopes)-1]
}
func (f *PLFrame) Close() {
	clear(f.Values)
	f.Values = nil
	f.Scopes = nil
	f.handled = nil
	f.processed = 0
	clear(f.Searches)
	f.Searches = nil
	f.InputCollation = sqltype.CollationRef{}
}

// EnterHandler installs invocation-private intrinsic values and returns the
// diagnostic restored by LeaveHandler. Nested blocks never mutate the program.
func (f *PLFrame) EnterHandler(scope *PLBlock, diagnostic *sqlstate.Error) *sqlstate.Error {
	previous := f.handled
	f.handled = diagnostic
	f.Enter(scope)
	f.Values[scope.Bindings["sqlstate"]] = sqltype.String(f.Program.Variables[scope.Bindings["sqlstate"]].Usage.Type, diagnostic.Code)
	f.Values[scope.Bindings["sqlerrm"]] = sqltype.String(f.Program.Variables[scope.Bindings["sqlerrm"]].Usage.Type, diagnostic.Message)
	return previous
}
func (f *PLFrame) LeaveHandler(scope *PLBlock, previous *sqlstate.Error) {
	f.Values[scope.Bindings["sqlstate"]] = sqltype.Value{}
	f.Values[scope.Bindings["sqlerrm"]] = sqltype.Value{}
	f.Leave(scope)
	f.handled = previous
}
func (f *PLFrame) HandledError() *sqlstate.Error { return f.handled }
func (f *PLFrame) RowCount() int64               { return f.processed }
func (f *PLFrame) SetRowCount(n int64)           { f.processed = n }

// Usage is invocation-private metadata; published declaration Usages stay immutable.
func (f *PLFrame) Usage(slot int) sqltype.Usage {
	variable := f.Program.Variables[slot]
	usage := variable.Usage
	if variable.Record && f.Values[slot].Type() != nil {
		usage = f.Values[slot].Type().Usage()
	}
	if variable.InheritInputCollation && f.InputCollation.ID != 0 {
		usage.Collation = f.InputCollation
	}
	return usage
}

// Parameter exports a lexical formal through the ordinary SQL parameter frame.
// An indeterminate RECORD has no tuple shape, but still needs its declared
// typed NULL at that transport boundary. Assigned records use Usage's real shape.
func (f *PLFrame) Parameter(slot int) sqltype.Value {
	value := f.Values[slot]
	if value.Type() == nil {
		return sqltype.Null(f.Usage(slot).Type)
	}
	return value
}

func plExpressionQuery(raw parser.Expr) *parser.Select {
	if raw == nil {
		return nil
	}
	return &parser.Select{Targets: []parser.Expr{raw}, Pos: raw.SourcePosition()}
}

func (p *PLProgram) resolvePLVariableType(
	decl parser.PLDeclaration,
	scopes []*PLBlock,
	collate PLCollationResolver,
	resolve plTypeResolver,
) (sqltype.Usage, bool, bool, error) {
	var usage sqltype.Usage
	var record, inherit, local bool
	if len(decl.Type.Copy.Parts) > 0 && !decl.Type.Row {
		names := plNames(decl.Type.Copy)
		if slot, found := p.Lookup(names, scopes); found {
			v := p.Variables[slot]
			usage, record, inherit, local = v.Usage, v.Record, v.InheritInputCollation, true
		} else if len(names) == 1 {
			return sqltype.Usage{}, false, false, &sqlstate.Error{
				Severity:            "ERROR",
				SeverityUnlocalized: "ERROR",
				Code:                "42704",
				Message:             fmt.Sprintf("variable %q does not exist", names[0]),
				Context:             fmt.Sprintf("compilation of PL/pgSQL function %q near line %d", p.Function, strings.Count(p.Source[:decl.Name.Pos.Offset], "\n")+1),
			}
		}
	}
	if !local {
		var err error
		usage, record, err = resolve(decl.Type)
		if err != nil {
			return usage, record, false, err
		}
		inherit = !record && usage.Collation.ID != 0 && len(decl.Type.Copy.Parts) == 0
	}
	if decl.Collation != nil {
		var err error
		usage, err = collate(usage, decl.Collation)
		if err != nil {
			return usage, record, false, err
		}
		inherit = false
	}
	return usage, record, inherit, nil
}
