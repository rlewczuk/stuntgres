package exec

import (
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/plan"
)

// PlannedVolatility inspects the physical surviving tree. Analysis properties
// deliberately retain dependence from eliminated CASE/COALESCE arms.
func PlannedVolatility(node expr.Expr) expr.Volatility {
	return PlannedPhysicalVolatility(node, false)
}

// COPY's supported nextval defaults are batch-safe, but their argument trees
// are still inspected. Other consumers retain ordinary physical volatility.
func PlannedPhysicalVolatility(node expr.Expr, copyNextval bool) expr.Volatility {
	return PlannedNodeVolatility(node, copyNextval, false)
}

func PlannedNodeVolatility(node expr.Expr, copyNextval, intrinsicOnly bool) expr.Volatility {
	if node == nil {
		return expr.Immutable
	}
	merge := func(a, b expr.Volatility) expr.Volatility {
		if b > a {
			return b
		}
		return a
	}
	children := func(args ...expr.Expr) expr.Volatility {
		if intrinsicOnly {
			return expr.Immutable
		}
		v := expr.Immutable
		for _, a := range args {
			v = merge(v, PlannedPhysicalVolatility(a, copyNextval))
		}
		return v
	}
	session := func(v expr.Volatility, dependent bool) expr.Volatility {
		if dependent {
			return merge(v, expr.Stable)
		}
		return v
	}
	switch n := node.(type) {
	case functions.SequenceCall:
		if copyNextval && n.Name == "nextval" {
			return children(n.Args...)
		}
		return n.Properties().Volatility
	case plan.AssignmentValueExpr:
		v := children(n.Base, n.Value)
		for target := n.Target; target != nil; target = target.Next {
			for _, sub := range target.Node.Subscripts {
				v = merge(v, children(sub.Lower, sub.Upper))
			}
			v = session(v, target.Reapply.SessionDependent())
		}
		return v
	case plan.RowExpr:
		return children(n.Fields...)
	case plan.FieldExpr:
		return children(n.Base)
	case plan.ArrayExpr:
		return children(n.Elements...)
	case plan.SubscriptExpr:
		var storage [13]expr.Expr
		return children(plan.SubscriptChildren(n, &storage)...)
	case plan.EarthCheckExpr:
		return children(n.Value)
	case plan.DomainValueExpr, plan.LiteralExpr, plan.ColumnExpr:
		return expr.Immutable
	case plan.CollationExpr:
		return children(n.Child)
	case plan.CoercionExpr:
		return session(children(n.Child), n.Plan.SessionDependent())
	case plan.RowComparisonExpr:
		v := expr.Immutable
		for _, pair := range n.Comparisons {
			if intrinsicOnly {
				v = merge(v, PlannedNodeVolatility(pair, false, true))
			} else {
				v = merge(v, PlannedVolatility(pair))
			}
		}
		return v
	case plan.ScalarArrayComparisonExpr:
		v := children(n.Left)
		if n.Array != nil {
			v = merge(v, children(n.Array))
		}
		v = merge(v, children(n.Items...))
		return session(v, n.Predicate.SessionDependent())
	case plan.ComparisonExpr:
		return session(children(n.Left, n.Right), n.Predicate.SessionDependent())
	case plan.SelectedOperatorExpr:
		return children(n.Provider)
	case plan.ArithmeticExpr:
		return session(children(n.Left, n.Right), n.Provider.SessionDependent())
	case plan.BitwiseExpr:
		return children(n.Left, n.Right)
	case plan.LikeExpr:
		return children(n.Left, n.Right)
	case plan.NullTestExpr:
		return children(n.Child)
	case plan.TruthTestExpr:
		return children(n.Child)
	case plan.LogicalExpr:
		return children(n.Left, n.Right)
	case plan.DistinctExpr:
		return session(children(n.Left, n.Right), n.Equality.SessionDependent())
	case plan.ConditionalExpr:
		return session(children(n.Args...), n.Comparison.SessionDependent())
	case plan.ExtensionPathsExpr:
		return merge(children(n.Arg), expr.Stable)
	case plan.InstalledEarthExpr:
		return merge(n.Procedure.Volatility, children(n.Args...))
	case plan.InstalledCubeExpr:
		return merge(n.Procedure.Volatility, children(n.Args...))
	case plan.InstalledSoundexExpr:
		return children(n.Args...)
	case plan.InstalledMetaphoneExpr:
		return children(n.Args...)
	case plan.InstalledLevenshteinExpr:
		return children(n.Args...)
	case plan.InstalledXML2Expr:
		return merge(n.Procedure.Volatility, children(n.Args...))
	case plan.InstalledSSLInfoExpr:
		return merge(n.Procedure.Volatility, children(n.Arg))
	case plan.InstalledUUIDOsspExpr:
		return merge(n.Procedure.Volatility, children(n.Args...))
	case plan.InstalledCryptoExpr:
		return merge(n.Procedure.Volatility, children(n.Args...))
	case plan.InstalledEarthPointExpr:
		return merge(n.Procedure.Volatility, children(n.Args[:]...))
	case plan.InstalledCubeSpatialExpr:
		return merge(n.Procedure.Volatility, children(n.Args[:]...))
	case plan.InstalledSegIntervalExpr:
		return merge(n.Procedure.Volatility, children(n.Args[:]...))
	case plan.InstalledTextExpr:
		return merge(n.Procedure.Volatility, children(n.Dictionary, n.Arg))
	case plan.CaseExpr:
		v := children(n.Test, n.Otherwise)
		for _, arm := range n.Arms {
			v = merge(v, children(arm.Condition, arm.Test, arm.Result))
			if n.Test != nil {
				v = session(v, arm.Equality.SessionDependent())
			}
		}
		return v
	case expr.Composite:
		// Last, so the explicit engine wrappers above keep precedence.
		intrinsic, ok := n.(expr.Intrinsic)
		if !ok {
			return n.Properties().Volatility
		}
		return merge(children(n.Children()...), intrinsic.IntrinsicVolatility())
	default:
		return node.Properties().Volatility
	}
}
