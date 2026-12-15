package sqltype

// LogicalSize is a deterministic decoded-data budget: a sixteen-byte value slot
// plus canonical scalar bytes and structural entries. JSONB charges its decoded
// tree, not the redundant rendered-text cache. It neither formats a value nor
// invokes type I/O, and is not Go heap or physical PostgreSQL tuple size.
// Immutable payloads make it safe during callback-free capture under Engine.Mu.
func (v Value) LogicalSize() int64 {
	if v.null {
		return 16
	}
	if v.jsonbPayload() != nil {
		return 16 + logicalJSONSize(v.jsonbPayload().root)
	}
	size := int64(16 + len(v.text))
	if v.arrayPayload() != nil {
		size += int64(8 * len(v.arrayPayload().dimensions))
		for _, element := range v.arrayPayload().elements {
			size += element.LogicalSize()
		}
	}
	if v.compositePayload() != nil {
		for _, field := range v.compositePayload().fields {
			size += field.LogicalSize()
		}
	}
	if v.xmlPayload() != nil {
		size += int64(len(v.xmlPayload().result.Original()))
	}
	if v.multirangePayload() != nil {
		for _, member := range v.multirangePayload().members {
			size += logicalRangeSize(member)
		}
	}
	if v.typ != nil && v.typ.BaseType().IsRange() {
		size += logicalRangeSize(v.rangeDatum)
	}
	if v.queryIntPayload() != nil {
		size += int64(16 * len(v.queryIntPayload().nodes))
	}
	if v.lqueryPayload() != nil {
		size += int64(len(v.lqueryPayload().text))
	}
	if v.ltreePayload() != nil {
		size += int64(len(v.ltreePayload().text))
	}
	if v.ltxtqueryPayload() != nil {
		size += int64(len(v.ltxtqueryPayload().text))
	}
	if v.hstorePayload() != nil {
		for _, pair := range v.hstorePayload().pairs {
			size += int64(16 + len(pair.key) + len(pair.value))
		}
	}
	if v.ftsVectorPayload() != nil {
		size += int64(len(v.ftsVectorPayload().String()))
	}
	if v.ftsQueryPayload() != nil {
		size += int64(len(v.ftsQueryPayload().String()))
	}
	if v.cubePayload() != nil {
		size += int64(8 * len(v.cubePayload().coordinates))
	}
	if v.geometryPayload() != nil {
		size += 32
	}
	if v.pathPayload() != nil {
		size += int64(16 * len(v.pathPayload().points))
	}
	if v.polygonPayload() != nil {
		size += int64(16 * len(v.polygonPayload().points))
	}
	if v.snapshotPayload() != nil {
		size += 16 + int64(8*len(v.snapshotPayload().members))
	}
	if v.statisticsPayload() != nil {
		size += int64(len(v.statisticsPayload().binary) + len(v.statisticsPayload().display))
	}
	return size
}

func logicalRangeSize(r rangeDatum) int64 {
	size := int64(16)
	for _, bound := range [2]rangeBound{r.lower, r.upper} {
		size += int64(16 + len(bound.coefficient))
		if bound.value != nil {
			size += bound.value.LogicalSize()
		}
	}
	return size
}

func logicalJSONSize(node jsonbNode) int64 {
	size := int64(16 + len(node.text) + len(node.number.digits))
	for _, item := range node.items {
		size += logicalJSONSize(item)
	}
	for _, field := range node.fields {
		size += int64(len(field.key)) + logicalJSONSize(field.value)
	}
	return size
}
