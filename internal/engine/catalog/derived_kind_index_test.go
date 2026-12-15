package catalog

import (
	"testing"

	"stuntgres/internal/engine/ids"
)

func TestDerivedKindIndexesAddressKeyingAndTypedNil(t *testing.T) {
	base, _, _ := catalogReadFixture()

	// Insert one entry of each indexed kind, including a mismatched map address
	// (map key a != d.Address()) to verify address-keying.
	extAddr := ids.ObjectAddress{ClassID: ids.ExtensionClassID, ObjectID: 5001}
	ext := &Extension{ObjectAddress: ids.ObjectAddress{ClassID: ids.ExtensionClassID, ObjectID: 9001}, ObjectName: "ext1", ObjectRevision: 1}
	base.SetDescriptor(extAddr, ext)

	foAddr := ids.ObjectAddress{ClassID: ids.ForeignServerClassID, ObjectID: 5002}
	fo := &ForeignObject{ObjectAddress: foAddr, ObjectName: "srv1", ObjectRevision: 1}
	base.SetDescriptor(foAddr, fo)

	nsAddr := ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 5003}
	ns := &Namespace{ObjectAddress: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 9003}, ObjectName: "ns_remap", ObjectRevision: 1}
	base.SetDescriptor(nsAddr, ns)

	langAddr := ids.ObjectAddress{ClassID: ids.LanguageClassID, ObjectID: 5004}
	lang := &Language{ObjectAddress: langAddr, ObjectName: "lang1", ObjectRevision: 1}
	base.SetDescriptor(langAddr, lang)

	trAddr := ids.ObjectAddress{ClassID: ids.TransformClassID, ObjectID: 5005}
	tr := &Transform{ObjectAddress: trAddr, ObjectRevision: 1}
	base.SetDescriptor(trAddr, tr)

	statAddr := ids.ObjectAddress{ClassID: ids.StatisticExtClassID, ObjectID: 5006}
	stat := &Statistics{ObjectAddress: statAddr, ObjectName: "stat1", ObjectRevision: 1}
	base.SetDescriptor(statAddr, stat)

	loAddr := ids.ObjectAddress{ClassID: ids.LargeObjectClassID, ObjectID: 5007}
	lo := &LargeObject{ObjectAddress: loAddr, ObjectName: "lo1", ObjectRevision: 1}
	base.SetDescriptor(loAddr, lo)

	dbAddr := ids.ObjectAddress{ClassID: ids.DatabaseClassID, ObjectID: 5008}
	db := &Database{ObjectAddress: dbAddr, ObjectName: "db1", ObjectRevision: 1}
	base.SetDescriptor(dbAddr, db)

	tsAddr := ids.ObjectAddress{ClassID: ids.TablespaceClassID, ObjectID: 5009}
	ts := &Tablespace{ObjectAddress: tsAddr, ObjectName: "ts1", ObjectRevision: 1}
	base.SetDescriptor(tsAddr, ts)

	paramAddr := ids.ObjectAddress{ClassID: ids.ParameterClassID, ObjectID: 5010}
	param := &Parameter{ObjectAddress: paramAddr, ObjectName: "work_mem", ObjectRevision: 1}
	base.SetDescriptor(paramAddr, param)

	// Verify typed-nil descriptors do not panic on SetDescriptor or replacement
	// in derived kind index updates.
	nilAddr := ids.ObjectAddress{ClassID: ids.ExtensionClassID, ObjectID: 5099}
	base.SetDescriptor(nilAddr, (*Extension)(nil))
	base.SetDescriptor(nilAddr, (*Database)(nil))
	base.SetDescriptor(nilAddr, (*Publication)(nil))
	base.RemoveDescriptor(nilAddr)

	// Verify mismatched-address Extension is indexed by map key extAddr.
	foundExt := false
	for a, d := range base.Extensions() {
		if a == extAddr && d == ext {
			foundExt = true
		}
	}
	if !foundExt {
		t.Fatalf("Extensions() did not yield mismatched-address entry at %v", extAddr)
	}

	// Verify mismatched-address Namespace is indexed by map key nsAddr and NamespaceCount matches.
	nsCount := 0
	foundNS := false
	for a, d := range base.Namespaces() {
		nsCount++
		if a == nsAddr && d == ns {
			foundNS = true
		}
	}
	if !foundNS {
		t.Fatalf("Namespaces() did not yield mismatched-address entry at %v", nsAddr)
	}
	if got := base.NamespaceCount(); got != nsCount {
		t.Fatalf("NamespaceCount() = %d, want %d", got, nsCount)
	}

	// Verify Read methods agree with State for all remaining indexed kinds.
	read := NewRead(nil, base)
	checkContains := func(name string, found bool) {
		t.Helper()
		if !found {
			t.Fatalf("%s did not contain expected entry", name)
		}
	}
	found := false
	for a, d := range read.ForeignObjects() {
		if a == foAddr && d == fo {
			found = true
		}
	}
	checkContains("ForeignObjects", found)

	found = false
	for a, d := range read.Languages() {
		if a == langAddr && d == lang {
			found = true
		}
	}
	checkContains("Languages", found)

	found = false
	for a, d := range read.Transforms() {
		if a == trAddr && d == tr {
			found = true
		}
	}
	checkContains("Transforms", found)

	found = false
	for a, d := range read.StatisticsDescriptors() {
		if a == statAddr && d == stat {
			found = true
		}
	}
	checkContains("StatisticsDescriptors", found)

	found = false
	for a, d := range read.LargeObjects() {
		if a == loAddr && d == lo {
			found = true
		}
	}
	checkContains("LargeObjects", found)

	found = false
	for a, d := range read.Databases() {
		if a == dbAddr && d == db {
			found = true
		}
	}
	checkContains("Databases", found)

	found = false
	for a, d := range read.Tablespaces() {
		if a == tsAddr && d == ts {
			found = true
		}
	}
	checkContains("Tablespaces", found)

	found = false
	for a, d := range read.Parameters() {
		if a == paramAddr && d == param {
			found = true
		}
	}
	checkContains("Parameters", found)

	// Clone preserves snapshot isolation when mutating base.
	snap := CloneState(base)
	base.RemoveDescriptor(extAddr)
	base.RemoveDescriptor(nsAddr)

	for a := range base.Extensions() {
		if a == extAddr {
			t.Fatalf("base.Extensions() still contains removed %v", extAddr)
		}
	}
	for a := range base.Namespaces() {
		if a == nsAddr {
			t.Fatalf("base.Namespaces() still contains removed %v", nsAddr)
		}
	}
	snapHasExt := false
	for a, d := range snap.Extensions() {
		if a == extAddr && d == ext {
			snapHasExt = true
		}
	}
	if !snapHasExt {
		t.Fatal("removing from base mutated cloned snapshot Extensions()")
	}
	if snap.NamespaceCount() != base.NamespaceCount()+1 {
		t.Fatalf("snap NamespaceCount() = %d, base = %d", snap.NamespaceCount(), base.NamespaceCount())
	}
}
