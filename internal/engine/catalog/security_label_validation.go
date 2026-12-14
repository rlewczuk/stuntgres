package catalog

import (
	"fmt"
	"iter"
)

func ValidateSecurityLabel(view Read, key SecurityLabelKey, record *SecurityLabelRecord) error {
	object := key.Object
	object.SubID = 0
	d := view.Get(object)
	owner := view.CatalogOwner()
	if owner == nil || owner.Sepgsql == nil {
		return fmt.Errorf("stuntgres: invalid security label authority")
	}
	policy := owner.Sepgsql
	if key.Provider != "selinux" ||
		record == nil ||
		record.PolicyID != policy.ID() ||
		record.PolicyVersion != policy.Version() ||
		!policy.Valid(record.Label) ||
		d == nil ||
		SepgsqlClass(d, key.Object.SubID) == "" {
		return fmt.Errorf("stuntgres: invalid security label authority")
	}
	return nil
}

func ValidateSecurityLabelChanges(view Read, changes iter.Seq2[SecurityLabelKey, *SecurityLabelRecord]) error {
	for key, record := range changes {
		if record == nil {
			continue
		}
		if err := ValidateSecurityLabel(view, key, record); err != nil {
			return err
		}
	}
	return nil
}

func ValidateSecurityLabels(view Read) error {
	for key, record := range view.State().SecurityLabels() {
		if err := ValidateSecurityLabel(view, key, record); err != nil {
			return err
		}
	}
	return nil
}
