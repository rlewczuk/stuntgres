package sqltype

import "stuntgres/internal/fts"

func (v Value) treePayload() *treePayload { p, _ := v.payload.(*treePayload); return p }
func (v Value) arrayPayload() *arrayPayload {
	switch p := v.payload.(type) {
	case *arrayPayload:
		return p
	case *statisticArrayPayload:
		return p.array
	default:
		return nil
	}
}
func (v Value) compositePayload() *compositePayload { p, _ := v.payload.(*compositePayload); return p }
func (v Value) jsonbPayload() *jsonbPayload         { p, _ := v.payload.(*jsonbPayload); return p }
func (v Value) xmlPayload() *xmlPayload             { p, _ := v.payload.(*xmlPayload); return p }
func (v Value) jsonpathPayload() *jsonpathPayload   { p, _ := v.payload.(*jsonpathPayload); return p }
func (v Value) multirangePayload() *multirangePayload {
	p, _ := v.payload.(*multirangePayload)
	return p
}
func (v Value) ftsVectorPayload() *fts.Vector     { p, _ := v.payload.(*fts.Vector); return p }
func (v Value) ftsQueryPayload() *fts.Query       { p, _ := v.payload.(*fts.Query); return p }
func (v Value) geometryPayload() *geometryPayload { p, _ := v.payload.(*geometryPayload); return p }
func (v Value) pathPayload() *pathPayload         { p, _ := v.payload.(*pathPayload); return p }
func (v Value) circlePayload() circleDatum        { p, _ := v.payload.(circleDatum); return p }
func (v Value) polygonPayload() *polygonPayload   { p, _ := v.payload.(*polygonPayload); return p }
func (v Value) snapshotPayload() *Snapshot        { p, _ := v.payload.(*Snapshot); return p }
func (v Value) statisticsPayload() *statisticsPayload {
	p, _ := v.payload.(*statisticsPayload)
	return p
}
func (v Value) statisticArrayPayload() *statisticArrayPayload {
	p, _ := v.payload.(*statisticArrayPayload)
	return p
}
func (v Value) ddlCommandPayload() *ddlCommandPayload {
	p, _ := v.payload.(*ddlCommandPayload)
	return p
}

func (v Value) queryIntPayload() *queryIntPayload   { p, _ := v.payload.(*queryIntPayload); return p }
func (v Value) segPayload() SegDatum                { p, _ := v.payload.(SegDatum); return p }
func (v Value) lqueryPayload() *lqueryPayload       { p, _ := v.payload.(*lqueryPayload); return p }
func (v Value) ltreePayload() *ltreePayload         { p, _ := v.payload.(*ltreePayload); return p }
func (v Value) ltxtqueryPayload() *ltxtqueryPayload { p, _ := v.payload.(*ltxtqueryPayload); return p }
func (v Value) hstorePayload() *hstorePayload       { p, _ := v.payload.(*hstorePayload); return p }
func (v Value) cubePayload() *cubePayload           { p, _ := v.payload.(*cubePayload); return p }
func (v Value) vectorPayload() *VectorDatum         { p, _ := v.payload.(*VectorDatum); return p }
func (v Value) halfvecPayload() *HalfvecDatum       { p, _ := v.payload.(*HalfvecDatum); return p }
func (v Value) sparsevecPayload() *SparsevecDatum   { p, _ := v.payload.(*SparsevecDatum); return p }
