package catalogreplace

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
)

// RemapSecurityLabels performs a complete private rekey, preserving signed
// attribute identity. No source record/map is mutated, including swap cycles.
func RemapSecurityLabels(next *catalog.State, mapping map[ids.ObjectAddress]ids.ObjectAddress) error {
	if next.SecurityLabelCount() == 0 || len(mapping) == 0 {
		return nil
	}
	records := make(map[catalog.SecurityLabelKey]*catalog.SecurityLabelRecord, next.SecurityLabelCount())
	for key, record := range next.SecurityLabels() {
		object := key.Object
		object.SubID = 0
		if target, ok := mapping[object]; ok {
			if target.ClassID != object.ClassID {
				return fmt.Errorf("stuntgres: cross-class security label remap")
			}
			target.SubID = key.Object.SubID
			key.Object = target
		}
		object = key.Object
		object.SubID = 0
		if d := next.Get(object); d == nil || catalog.SepgsqlClass(d, key.Object.SubID) == "" || records[key] != nil {
			return fmt.Errorf("stuntgres: invalid security label replacement identity")
		}
		records[key] = record
	}
	next.ClearSecurityLabels()
	for key, record := range records {
		next.SetSecurityLabel(key, record)
	}
	return nil
}
func RetainTemporarySecurityLabels(current catalog.Read, next *catalog.State, temporary map[ids.ObjectAddress]catalog.Descriptor) error {
	for key, record := range current.State().SecurityLabels() {
		object := key.Object
		object.SubID = 0
		if retained := temporary[object]; retained != nil {
			if next.Get(object) != retained || next.SecurityLabel(key) != nil || catalog.SepgsqlClass(retained, key.Object.SubID) == "" {
				return fmt.Errorf("stuntgres: conflicting retained temporary security label")
			}
			next.SetSecurityLabel(key, record)
		}
	}
	return nil
}
