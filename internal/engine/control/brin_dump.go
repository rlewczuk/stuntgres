package control

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/dump"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/table"
)

// brinDumpState owns only immutable captured metadata and translated addresses.
type brinDumpState struct {
	Width   index.BrinWidthReplay
	Owner   string
	Unknown []int
}

func (c *dumpCollection) collectBrinMaintenance(ctx context.Context) error {
	var tables map[ids.ObjectAddress]*table.DumpRelation
	for address, root := range c.source.IndexRoots {
		if err := ctx.Err(); err != nil {
			return err
		}
		if root == nil || root.Brin == nil {
			continue
		}
		descriptor, ok := c.originalCatalog.Relation(address)
		if !ok || descriptor.SQLIndex == nil || descriptor.SQLIndex.Method != catalog.BrinMethod || temporaryDumpObject(c.source.State, descriptor) {
			continue
		}
		if tables == nil {
			tables = make(map[ids.ObjectAddress]*table.DumpRelation, len(c.tables)+len(c.materialized))
			for i := range c.tables {
				tables[c.tables[i].Descriptor.Address()] = &c.tables[i]
			}
			for i := range c.materialized {
				tables[c.materialized[i].Descriptor.Address()] = &c.materialized[i]
			}
		}
		t := tables[descriptor.SQLIndex.Parent]
		if t == nil {
			return fmt.Errorf("stuntgres: missing BRIN dump parent")
		}
		owner, err := c.domainRoles.Descriptor(descriptor.Owner)
		if err != nil {
			return err
		}
		width := root.Brin.EffectivePagesPerRange
		state := brinDumpState{Width: index.BrinWidthReplay{Schema: c.originalCatalog.Get(descriptor.Namespace()).Name(), Name: descriptor.Name(), Width: width}, Owner: owner.Name}
		stored := c.source.Relations[descriptor.SQLIndex.Parent]
		var positions map[index.RowIdentity]int
		if stored != nil && stored.Headers != nil {
			positions = make(map[index.RowIdentity]int, len(stored.Versions))
			for slot, row := range stored.Versions {
				positions[index.RowIdentity{Row: row.Row, Version: row.Version}] = slot
			}
		}
		var unknown map[int]bool
		destination := 0
		for source, version := range t.VisibleSlots(ctx) {
			if positions != nil {
				slot, ok := positions[index.RowIdentity{Row: version.Row, Version: version.Version}]
				if !ok {
					if unknown == nil {
						unknown = make(map[int]bool)
					}
					unknown[destination/width] = true
					destination++
					continue
				}
				source = slot
			}
			ordinal := source / width
			if ordinal >= len(root.Brin.Ranges) || !root.Brin.Ranges[ordinal].Summarized {
				if unknown == nil {
					unknown = make(map[int]bool)
				}
				unknown[destination/width] = true
			}
			destination++
		}
		for ordinal := range unknown {
			state.Unknown = append(state.Unknown, ordinal*width)
		}
		slices.Sort(state.Unknown)
		c.brinMaintenance = append(c.brinMaintenance, state)
	}
	return ctx.Err()
}

func emitDumpBrinMaintenance(ctx context.Context, s *dumpScript, w *dumpWriter) error {
	slices.SortFunc(s.brinMaintenance, func(a, b brinDumpState) int { return strings.Compare(a.Width.Qualified(), b.Width.Qualified()) })
	for _, state := range s.brinMaintenance {
		if err := ctx.Err(); err != nil {
			return err
		}
		comment, err := state.Width.Comment()
		if err != nil {
			return err
		}
		if err := w.emit(comment); err != nil {
			return err
		}
		if len(state.Unknown) == 0 {
			continue
		}
		if err := w.setOwner(state.Owner); err != nil {
			return err
		}
		for _, block := range state.Unknown {
			if err := w.emit(fmt.Sprintf("SELECT pg_catalog.brin_desummarize_range(%s::pg_catalog.regclass, %d::pg_catalog.int8);\n", dump.CommentLiteral(state.Width.Qualified()), block)); err != nil {
				return err
			}
		}
	}
	return nil
}
