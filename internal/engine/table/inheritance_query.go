package table

import (
	"errors"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/visibility"
	"stuntgres/internal/sqltype"
)

func CaptureInheritanceQueryPrefix(
	catalogView catalog.Read,
	view *visibility.View,
	leaf exec.Leaf,
	token ids.SessionToken,
	capture ...func(exec.Leaf) (*exec.Source, error),
) (*exec.Source, error) {
	if leaf.Only || !catalog.InheritanceHasChildren(catalogView, leaf.Ref.Address) {
		if leaf.Relation.RelationKind == catalog.ForeignRelation && len(capture) != 0 {
			return capture[0](leaf)
		}
		return exec.CapturePrefix(view, leaf.Ref)
	}
	pin := view.Retain()
	if pin == nil {
		return nil, errors.New("stuntgres: visibility view is released")
	}
	source := &exec.Source{Kind: exec.SourceInheritance, Ref: leaf.Ref, View: pin, Inheritance: exec.InheritanceRows{
		Segments: make([]exec.InheritanceQuerySegment, 0),
	}}
	err := InheritanceQueryClosure(catalogView, leaf.Relation, token, func(physical *catalog.Relation) error {
		child := leaf
		child.Ref.Address, child.Relation = physical.Address(), physical
		child.Storage = view.Data().GenerationAt(physical.Address())
		layout, err := catalog.InheritanceQueryLayout(leaf.Relation, physical)
		if err != nil {
			return err
		}
		var prefix *exec.Source
		if physical.RelationKind == catalog.ForeignRelation && len(capture) != 0 {
			prefix, err = capture[0](child)
		} else {
			prefix, err = exec.CapturePrefix(view, child.Ref)
		}
		if err != nil {
			return err
		}
		segment := exec.InheritanceQuerySegment{Leaf: child, Prefix: prefix, Layout: layout}
		if layout != nil {
			segment.Scratch = make([]sqltype.Value, len(layout))
		}
		source.Inheritance.Segments = append(source.Inheritance.Segments, segment)
		return nil
	})
	if err != nil {
		source.Close()
		return nil, err
	}
	// Foreign TEMP branches may leave just the original physical relation.
	if len(source.Inheritance.Segments) == 1 {
		prefix := source.Inheritance.Segments[0].Prefix
		source.Inheritance.Segments = nil
		source.Close()
		return prefix, nil
	}
	source.Inheritance.Ends = make([]int, len(source.Inheritance.Segments))
	total := 0
	for i, segment := range source.Inheritance.Segments {
		total += segment.Prefix.Count()
		source.Inheritance.Ends[i] = total
	}
	return source, nil
}
