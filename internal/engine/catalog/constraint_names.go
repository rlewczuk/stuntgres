package catalog

import (
	"strconv"
	"unicode/utf8"

	"stuntgres/internal/engine/ids"
)

// Names are namespace-wide only when generated. Explicit names are relation-local.
func ConstraintNames(read Read, namespace ids.ObjectAddress, candidate *Relation, reader ...DefinitionReader) map[string]bool {
	names := make(map[string]bool)
	descriptors := func(yield func(ids.ObjectAddress, Descriptor) bool) {
		for address, descriptor := range read.Descriptors() {
			if !yield(address, descriptor) {
				return
			}
		}
	}
	if len(reader) != 0 && reader[0] != nil {
		descriptors = reader[0].Descriptors()
	}
	for _, descriptor := range descriptors {
		if candidate != nil && descriptor.Address() == candidate.Address() {
			descriptor = candidate
		}
		if domain, ok := descriptor.(*Type); ok && domain.ObjectNamespace == namespace {
			if domain.DomainNotNull != nil {
				names[domain.DomainNotNull.Name] = true
			}
			for _, constraint := range domain.DomainChecks {
				names[constraint.Name] = true
			}
		}
		if relation, ok := descriptor.(*Relation); ok && relation.Namespace() == namespace {
			visitRelationConstraints(relation, func(name string, _ ids.OID) bool {
				names[name] = true
				return false
			})
		}
	}
	return names
}

// visitRelationConstraints visits every constraint fact of d, one (name, OID)
// pair each: the five table-constraint slices in their fixed order, then the
// trigger-backed facts. It is the single allocation-free definition of the
// fact sources; the callback stops the walk by returning true. Generated
// OID-zero table facts are visited because their relation-local name still
// counts, while an ordinary trigger's zero constraint OID is not a fact.
func visitRelationConstraints(d *Relation, visit func(name string, oid ids.OID) bool) {
	for i := range d.Constraints.NotNull {
		c := &d.Constraints.NotNull[i]
		if visit(c.Name, c.OID) {
			return
		}
	}
	for i := range d.Constraints.Check {
		c := &d.Constraints.Check[i]
		if visit(c.Name, c.OID) {
			return
		}
	}
	for i := range d.Constraints.Unique {
		c := &d.Constraints.Unique[i]
		if visit(c.Name, c.OID) {
			return
		}
	}
	for i := range d.Constraints.Exclusion {
		c := &d.Constraints.Exclusion[i]
		if visit(c.Name, c.OID) {
			return
		}
	}
	for i := range d.Constraints.ForeignKeys {
		c := &d.Constraints.ForeignKeys[i]
		if visit(c.Name, c.OID) {
			return
		}
	}
	if d.Triggers == nil {
		return
	}
	for i := range d.Triggers.Len() {
		oid := d.Triggers.ConstraintOID(i)
		if oid == 0 {
			continue
		}
		if visit(d.Triggers.ConstraintName(i), oid) {
			return
		}
	}
}

// Explicit names are relation-local and span every admitted constraint kind.
// Keep this allocation-free lookup shared by NN additions and FK attachment.
func RelationConstraintNameExists(d *Relation, name string) bool {
	found := false
	visitRelationConstraints(d, func(candidate string, _ ids.OID) bool {
		found = candidate == name
		return found
	})
	return found
}

// ClipGeneratedNameParts trims table and column to fit within budget bytes
// while preserving UTF-8 rune boundaries, reducing the right side on ties.
func ClipGeneratedNameParts(table, column string, budget int) (string, string) {
	if budget < 0 {
		budget = 0
	}
	left, right := len(table), len(column)
	for left+right > budget {
		if left > right {
			left--
		} else {
			right--
		}
	}
	for left > 0 && left < len(table) && !utf8.RuneStart(table[left]) {
		left--
	}
	for right > 0 && right < len(column) && !utf8.RuneStart(column[right]) {
		right--
	}
	return table[:left], column[:right]
}

func GeneratedConstraintName(table, column, base string, used map[string]bool) string {
	suffix := 0
	if base == "" { // A collision on an already-complete name starts at _1.
		suffix = 1
	}
	for ; ; suffix++ {
		label := base
		if suffix != 0 {
			label += strconv.Itoa(suffix)
		}
		separators := 1
		if column != "" {
			separators++
		}
		clippedTable, clippedColumn := ClipGeneratedNameParts(table, column, 63-len(label)-separators)
		name := clippedTable + "_"
		if column != "" {
			name += clippedColumn + "_"
		}
		name += label
		if !used[name] {
			return name
		}
	}
}
