package catalog

import "stuntgres/internal/engine/ids"

// Constraint comments are relation-owned metadata keyed by the pg_constraint
// OID, like trigger comments. A stored entry is meaningful only while the OID
// still addresses a live pg_constraint row on that relation: a table
// constraint or a trigger-backed constraint. Reads filter through this rule,
// which makes a dropped constraint's entry inert; OIDs are never reused.

// liveConstraint reports whether oid is a live constraint of d.
func liveConstraint(d *Relation, oid ids.OID) bool {
	if oid == 0 {
		return false
	}
	found := false
	visitRelationConstraints(d, func(_ string, candidate ids.OID) bool {
		found = candidate == oid
		return found
	})
	return found
}

// ConstraintOIDByName resolves a live constraint name on d. Explicit names are
// relation-local; generated OID-zero facts never address a constraint.
func ConstraintOIDByName(d *Relation, name string) (ids.OID, bool) {
	var found ids.OID
	visitRelationConstraints(d, func(candidate string, oid ids.OID) bool {
		if oid != 0 && candidate == name {
			found = oid
			return true
		}
		return false
	})
	return found, found != 0
}

// ConstraintNameByOID returns the relation-local name of a live constraint.
func ConstraintNameByOID(d *Relation, oid ids.OID) (string, bool) {
	name, found := "", false
	visitRelationConstraints(d, func(candidate string, candidateOID ids.OID) bool {
		if candidateOID == oid {
			name, found = candidate, true
			return true
		}
		return false
	})
	return name, found
}

// ConstraintCommentText returns the stored text of a live constraint comment.
func ConstraintCommentText(view Read, oid ids.OID) (string, bool) {
	for _, d := range view.Relations() {
		text, ok := d.ConstraintComments[oid]
		if !ok || text == "" || !liveConstraint(d, oid) {
			continue
		}
		return text, true
	}
	return "", false
}

// VisitConstraintComments visits every live stored constraint comment. The
// common uncommented catalog returns after the fast-path scan.
func VisitConstraintComments(view Read, visit func(d *Relation, oid ids.OID, text string) error) error {
	commented := false
	for _, d := range view.Relations() {
		if len(d.ConstraintComments) != 0 {
			commented = true
			break
		}
	}
	if !commented {
		return nil
	}
	for _, d := range view.Relations() {
		for oid, text := range d.ConstraintComments {
			if text == "" || !liveConstraint(d, oid) {
				continue
			}
			if err := visit(d, oid, text); err != nil {
				return err
			}
		}
	}
	return nil
}
