package control

import (
	"context"
	"slices"
	"strings"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/index"
)

func (c *dumpCollection) captureGin(ctx context.Context) error {
	for _, target := range c.originalCatalog.Relations() {
		if target.SQLIndex == nil || target.SQLIndex.Method != catalog.GinMethod || temporaryDumpObject(c.source.State, target) {
			continue
		}
		if parent, ok := c.originalCatalog.Relation(target.SQLIndex.Parent); ok && parent.Partition != nil {
			continue // A partitioned parent's index is metadata only: no root or store to capture.
		}
		record, err := index.CaptureGinSplit(
			ctx,
			c.originalCatalog,
			target,
			c.source.IndexRoots[target.Address()],
			c.source.Relations[target.SQLIndex.Parent],
			c.source.Frontier,
		)
		if err != nil {
			return err
		}
		c.ginIndexes = append(c.ginIndexes, record)
		if table, ok := c.tableIndices[target.SQLIndex.Parent.ObjectID]; ok {
			c.tables[table].GinReplay = true
		}
	}
	slices.SortFunc(c.ginIndexes, func(a, b index.GinDumpIndex) int {
		if order := strings.Compare(a.Schema, b.Schema); order != 0 {
			return order
		}
		return strings.Compare(a.Name, b.Name)
	})
	return ctx.Err()
}
func emitDumpGin(ctx context.Context, s *dumpScript, w *dumpWriter) error {
	for _, record := range s.ginIndexes {
		if err := ctx.Err(); err != nil {
			return err
		}
		line, err := index.EncodeGinIndex(record)
		if err != nil {
			return err
		}
		if err := w.emit(line); err != nil {
			return err
		}
	}
	return ctx.Err()
}
