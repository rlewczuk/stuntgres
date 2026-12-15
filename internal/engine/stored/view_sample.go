package stored

import (
	"context"
	"fmt"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func (v *View) sampleProcedure(read catalog.Read, path analyze.ViewLiteralPath) (*catalog.Procedure, error) {
	project := v.parts.Frames[path.Query]
	if project == nil {
		return nil, fmt.Errorf("stuntgres: missing sampling frame")
	}
	source := viewSourceAt(analyze.ViewFromRoot(project), path.Target)
	return v.sampleSourceProcedure(read, path, source)
}

// Validate executable leaves as well as retained presentation frames: a query
// rewrite can replace the former without replacing the latter.
func (v *View) sampleSourceProcedure(read catalog.Read, path analyze.ViewLiteralPath, source *plan.SourceNode) (*catalog.Procedure, error) {
	ref, exists := v.parts.Capture.RoutineRefs[path]
	consumer, _ := read.Relation(v.parts.Consumer)
	if !exists ||
		ref.Address.ClassID != ids.ProcedureClassID ||
		ref.Address.SubID != 0 ||
		!ViewReferenceValid(read, consumer, ref) ||
		ref.Epoch != read.Epoch() && (consumer == nil || ViewOf(consumer) != v) {
		return nil, fmt.Errorf("stuntgres: missing or stale frozen sampling reference")
	}
	if source == nil ||
		source.Sample == nil ||
		source.Sample.Handler != ref ||
		source.Sample.Procedure == nil ||
		source.Sample.Procedure.Address() != ref.Address {
		return nil, fmt.Errorf("stuntgres: mismatched frozen sampling occurrence")
	}
	procedure, ok := read.Procedure(ref.Address)
	if !ok || !routine.SameRoutineDeclaration(procedure, source.Sample.Procedure) {
		return nil, ids.ErrCatalogReplaced
	}
	recipe, err := extension.SamplingRecipeOf(read, procedure)
	if err != nil {
		return nil, err
	}
	if source.Sample.Argument == nil || source.Sample.Argument.ResultUsage().Type == nil || source.Sample.Argument.ResultUsage().Type.ID() != recipe.Argument {
		return nil, fmt.Errorf("stuntgres: mismatched frozen sampling argument")
	}
	if source.Sample.Seed != nil && (source.Sample.Seed.ResultUsage().Type == nil || source.Sample.Seed.ResultUsage().Type.ID() != sqltype.Float8) {
		return nil, fmt.Errorf("stuntgres: mismatched frozen sampling seed")
	}
	if source.Sample.Seed != nil && !recipe.Repeatable() {
		return nil, fmt.Errorf("stuntgres: sampling seed on a non-repeatable method")
	}
	for _, dependency := range v.parts.Dependencies {
		if dependency.Ref == ref && dependency.Revision != 0 && dependency.Purpose == catalog.DefinitionDependency {
			return procedure, nil
		}
	}
	return nil, fmt.Errorf("stuntgres: missing frozen sampling dependency")
}

func sampleSyntax(item parser.FromItem) *parser.TableSample {
	for {
		switch n := item.(type) {
		case *parser.TableReference:
			return n.Sample
		case *parser.AliasReference:
			item = n.Input
		default:
			return nil
		}
	}
}

func (v *QueryRenderer) sampleSQL(ctx context.Context, read catalog.Read, source *plan.SourceNode, raw *parser.TableSample) (string, error) {
	if raw == nil && source.Sample == nil {
		return "", nil
	}
	if raw == nil || source.Sample == nil || len(raw.Arguments) != 1 || (raw.Repeatable != nil) != (source.Sample.Seed != nil) {
		return "", fmt.Errorf("stuntgres: invalid frozen sampling syntax")
	}
	path := analyze.ViewLiteralPath{Query: v.Frame, Clause: analyze.ViewSampleHandler, Target: source.Occurrence}
	procedure, err := v.sampleProcedure(read, path)
	if err != nil {
		return "", err
	}
	name, err := v.providerProcedureName(read, procedure)
	if err != nil {
		return "", err
	}
	path.Clause = analyze.ViewSampleLiteral
	count, err := v.ExpressionSQL(ctx, read, raw.Arguments[0], path)
	if err != nil {
		return "", err
	}
	text := " TABLESAMPLE " + name + " (" + count + ")"
	if raw.Repeatable == nil {
		return text, nil
	}
	path.Clause = analyze.ViewSampleSeed
	seed, err := v.ExpressionSQL(ctx, read, raw.Repeatable, path)
	if err != nil {
		return "", err
	}
	return text + " REPEATABLE (" + seed + ")", nil
}
