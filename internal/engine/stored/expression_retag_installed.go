package stored

import (
	"errors"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/plan"
)

const (
	retagSyncRef uint8 = 1 << iota
	retagFromInfoRef
	retagPropagateProcErr
)

func stockProvider[T comparable](of func(*catalog.Procedure) T, stock T) func(*catalog.Procedure) bool {
	return func(p *catalog.Procedure) bool { return of(p) == stock }
}

func (w *retagWalker) installedWrapper(ch retagChildren, node expr.Expr) (expr.Expr, bool, error) {
	spec := installedSpecOf(node)
	if spec == nil || !spec.hasRetag {
		return nil, false, errors.New("stuntgres: unsupported installed expression")
	}
	switch n := node.(type) {
	case plan.InstalledAutoprewarmExpr:
		if n.Procedure == nil || n.RoutineReference != n.Procedure {
			return nil, false, errors.New("stuntgres: invalid installed autoprewarm carrier")
		}
	case plan.InstalledTextExpr:
		if !n.ValidTypes() {
			return nil, false, errors.New("stuntgres: invalid installed function type capture")
		}
	case plan.InstalledPgStatStatementsResetExpr:
		if n.Procedure == nil || n.RoutineReference != n.Procedure {
			return nil, false, errors.New("stuntgres: invalid statement statistics reset expression")
		}
	case plan.InstalledDblinkNotifyExpr:
		if n.Procedure == nil || n.RoutineReference != n.Procedure {
			return nil, false, errors.New("stuntgres: invalid dblink_get_notify expression")
		}
	}
	kids, _ := plan.InstalledChildren(node)
	mapped := ch.children(kids)
	if w.err != nil {
		return node, false, w.err
	}
	capture, _ := plan.InstalledCapture(node)
	var proc *catalog.Procedure
	var ok bool
	if spec.flags&retagFromInfoRef != 0 {
		proc, ok = w.info.RoutineReference.(*catalog.Procedure)
		ok = ok && proc != nil
	} else {
		proc, ok = w.originalProcedure(capture.Procedure)
		if spec.flags&retagPropagateProcErr != 0 && w.err != nil {
			return nil, false, w.err
		}
		ok = ok && (spec.stock == nil || spec.stock(proc))
	}
	if !ok {
		return nil, false, errors.New(spec.missing)
	}
	w.changed = w.changed || capture.Procedure != proc
	if spec.flags&retagSyncRef != 0 {
		w.info.RoutineReference = proc
	}
	rebound, err := w.applyInstalledRetag(node, proc, mapped)
	if err != nil {
		return nil, false, err
	}
	w.err = validateInstalledRetag(rebound, w.view)
	return w.result(node, rebound)
}

func (w *retagWalker) applyInstalledRetag(node expr.Expr, proc *catalog.Procedure, args []expr.Expr) (rebound expr.Expr, err error) {
	switch n := node.(type) {
	case plan.InstalledEarthExpr:
		earth := n.Plan.Earth()
		if earth != nil {
			earth = w.retainedType(earth)
		}
		w.changed = w.changed || earth != n.Plan.Earth()
		n.EarthCoordinate, err = functions.NewEarthCoordinate(w.info, n.Plan.Operation(), earth, args)
		n.Procedure = proc
		return n, err
	case plan.InstalledCubeExpr:
		cubeType := w.retainedType(n.CubeType)
		w.changed = w.changed || n.CubeType != cubeType
		n.Args, n.Procedure, n.CubeType, n.Info = args, proc, cubeType, w.info
		return n, nil
	case plan.InstalledXML2Expr:
		n.Args, n.Procedure, n.Info = args, proc, w.info
		if n.Kernel != nil {
			kernel, ok := w.originalProcedure(n.Kernel)
			if !ok || extension.XML2ProviderOf(kernel) != extension.StockXML2 {
				return nil, errors.New("stuntgres: missing remapped xml2 kernel")
			}
			w.changed = w.changed || n.Kernel != kernel
			n.Kernel = kernel
		}
		return n, nil
	case plan.InstalledTextExpr:
		if n.Dictionary != nil {
			n.Dictionary, n.Arg = args[0], args[1]
		} else {
			n.Arg = args[0]
		}
		n.Procedure, n.Info = proc, w.info
		return n.CaptureTypes(w.view), nil
	case plan.InstalledSoundexExpr:
		n.Soundex, err = n.Reconstruct(w.info, args)
		n.Procedure = proc
		return n, err
	case plan.InstalledMetaphoneExpr:
		n.Metaphone, err = n.Reconstruct(w.info, args)
		n.Procedure = proc
		return n, err
	case plan.InstalledLevenshteinExpr:
		n.Levenshtein, err = n.Reconstruct(w.info, args)
		n.Procedure = proc
		return n, err
	case plan.InstalledUUIDOsspExpr:
		n.UUIDGeneration, err = n.Reconstruct(w.info, args, nil)
		n.Procedure = proc
		return n, err
	case plan.InstalledCryptoExpr:
		n.Pgcrypto, err = n.Reconstruct(w.info, args)
		n.Procedure = proc
		return n, err
	case plan.InstalledEarthPointExpr:
		n.EarthPoint, err = functions.NewEarthPoint(w.info, [2]expr.Expr{args[0], args[1]})
		n.Procedure = proc
		return n, err
	case plan.InstalledCubeSpatialExpr:
		n.CubeSpatial, err = functions.NewCubeSpatial(w.info, n.Plan.Operation(), [2]expr.Expr{args[0], args[1]})
		n.Procedure = proc
		return n, err
	case plan.InstalledSegIntervalExpr:
		n.SegInterval, err = functions.NewSegInterval(w.info, n.Plan.Operation(), [2]expr.Expr{args[0], args[1]})
		n.Procedure = proc
		return n, err
	case plan.InstalledPgPrewarmExpr:
		n.Args, n.Procedure, n.Info = args, proc, w.info
		return n, nil
	case plan.InstalledAutoprewarmExpr:
		n.Procedure = proc
		n.Autoprewarm, err = n.Autoprewarm.RetagInfo(w.info)
		return n, err
	case plan.InstalledPgFreespaceExpr:
		n.Args, n.Procedure, n.Info = args, proc, w.info
		return n, nil
	case plan.InstalledPgBuffercacheEvictionExpr:
		n.Args, n.Procedure, n.Info = args, proc, w.info
		return n, nil
	case plan.InstalledPgvisibilityExpr:
		n.Args, n.Procedure, n.Info = args, proc, w.info
		return n, nil
	case plan.InstalledPgsurgeryExpr:
		n.Args, n.Procedure, n.Info = args, proc, w.info
		return n, nil
	case plan.InstalledPgstattupleExpr:
		n.Args, n.Procedure, n.Info = args, proc, w.info
		return n, nil
	case plan.InstalledPgstattupleStatsExpr:
		n.Args, n.Procedure, n.Info = args, proc, w.info
		return n, nil
	case plan.InstalledPageinspectExpr:
		n.Args, n.Procedure, n.Info = args, proc, w.info
		return n, nil
	case plan.InstalledAmcheckExpr:
		n.Args, n.Procedure, n.Info = args, proc, w.info
		return n, nil
	case plan.InstalledConnectbyExpr:
		n.Args, n.Procedure, n.Info = args, proc, w.info
		return n, nil
	case plan.InstalledTablefuncCrosstabExpr:
		n.Args, n.Procedure, n.Info = args, proc, w.info
		return n, nil
	case plan.InstalledXML2XPathTableExpr:
		n.Args, n.Procedure, n.Info = args, proc, w.info
		return n, nil
	case plan.InstalledDblinkGetResultExpr:
		copy(n.Args[:], args)
		n.Procedure, n.Info = proc, w.info
		return n, nil
	case plan.InstalledDblinkFetchExpr:
		copy(n.Args[:], args)
		n.Procedure, n.Info = proc, w.info
		return n, nil
	case plan.InstalledDblinkCursorExpr:
		copy(n.Args[:], args)
		n.Procedure, n.Info = proc, w.info
		return n, nil
	case plan.InstalledDblinkAsyncExpr:
		copy(n.Args[:], args)
		n.Procedure, n.Info = proc, w.info
		return n, nil
	case plan.InstalledDblinkQueryExpr:
		copy(n.Args[:], args)
		n.Procedure, n.Info = proc, w.info
		return n, nil
	case plan.InstalledDblinkConnectionExpr:
		copy(n.Args[:], args)
		n.Procedure, n.Info = proc, w.info
		return n, nil
	case plan.InstalledDblinkBuildSQLDeleteExpr:
		copy(n.Args[:], args)
		n.Procedure, n.Info = proc, w.info
		return n, nil
	case plan.InstalledDblinkBuildSQLInsertExpr:
		copy(n.Args[:], args)
		n.Procedure, n.Info = proc, w.info
		return n, nil
	case plan.InstalledDblinkBuildSQLUpdateExpr:
		copy(n.Args[:], args)
		n.Procedure, n.Info = proc, w.info
		return n, nil
	case plan.InstalledTablefuncNormalExpr:
		copy(n.Args[:], args)
		n.Procedure, n.Info = proc, w.info
		return n, nil
	case plan.InstalledPgStatStatementsResetExpr:
		copy(n.Args[:], args)
		n.Procedure, n.Info = proc, w.info
		return n, nil
	case plan.InstalledVerifyHeapamExpr:
		copy(n.Args[:], args)
		n.Procedure, n.Info = proc, w.info
		return n, nil
	case plan.InstalledPgrowlocksExpr:
		n.Arg, n.Procedure, n.Info = args[0], proc, w.info
		return n, nil
	case plan.InstalledDblinkGetPkeyExpr:
		n.Arg, n.Procedure, n.Info = args[0], proc, w.info
		return n, nil
	case plan.InstalledDblinkNotifyExpr:
		if len(args) == 1 {
			n.Arg = args[0]
		}
		n.Procedure, n.Info = proc, w.info
		return n, nil
	case plan.InstalledPgpArmorHeadersExpr:
		n.Arg, n.Procedure, n.Info = args[0], proc, w.info
		return n, nil
	case plan.InstalledSSLInfoExpr:
		if len(args) == 1 {
			n.Arg = args[0]
		}
		n.Procedure, n.Info = proc, w.info
		return n, nil
	case plan.InstalledPgStatStatementsExpr:
		if len(args) == 1 {
			n.ShowText = args[0]
		}
		n.Procedure, n.Info = proc, w.info
		return n, nil
	case plan.InstalledPgBuffercacheAggregateExpr:
		n.Procedure, n.Info = proc, w.info
		return n, nil
	case plan.InstalledAutoincExpr:
		n.Procedure, n.Info = proc, w.info
		return n, nil
	case plan.InstalledPgBuffercacheExpr:
		n.Procedure, n.Info = proc, w.info
		return n, nil
	default:
		return nil, errors.New("stuntgres: unsupported installed expression")
	}
}

func validateInstalledRetag(node expr.Expr, view catalog.Read) error {
	switch n := node.(type) {
	case plan.InstalledAutoincExpr:
		if view.State() != nil {
			return ValidateInstalledAutoinc(n, view)
		}
		return n.ValidateStoredProvider()
	case plan.InstalledXML2Expr:
		return ValidateInstalledXML2(n, view)
	case plan.InstalledTextExpr:
		if ValidateInstalledText(n, view) != nil {
			return errors.New("stuntgres: invalid remapped installed function")
		}
		return nil
	}
	return installedFormOf(node).validate(node, view)
}
