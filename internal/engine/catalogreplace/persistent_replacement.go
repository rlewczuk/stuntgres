package catalogreplace

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
)

// PersistentReplacementCatalog returns the private candidate a catalog
// replacement installs: view without its temporary namespaces, their members,
// names and operator/procedure index entries, and the defaults that named them.
//
// Replacement transfers only portable objects. SessionToken authority belongs
// to the source physical session and cannot be imported, even by self replacement:
// the destination overlays its exact current live TEMP objects after capture.
// Keep the supplied published view immutable and use this private candidate for
// provider validation and generator/storage capture as well as installation.
func PersistentReplacementCatalog(view catalog.Read) (catalog.Read, error) {
	return replacementCatalog(view, false, true)
}

// DatabaseTemplateCatalog uses the replacement projection for a database copy.
// Contents retain TEMP catalog metadata; the destination's initial base does
// not, so imported source descriptors cannot masquerade as retained live TEMP.
// Session ownership and backing are reminted by the shared replacement owner.
func DatabaseTemplateCatalog(view catalog.Read, retainTemporary bool) (catalog.Read, error) {
	return replacementCatalog(view, retainTemporary, false)
}

func replacementCatalog(view catalog.Read, retainTemporary, rejectTemporaryExtension bool) (catalog.Read, error) {
	for _, extension := range view.Extensions() {
		namespace, ok := view.Namespace(extension.TargetNamespace)
		if !ok {
			return catalog.Read{}, fmt.Errorf("stuntgres: extension namespace is missing")
		}
		if rejectTemporaryExtension && namespace.Temporary != (ids.SessionToken{}) {
			return catalog.Read{}, fmt.Errorf("stuntgres: temporary extension installation is not portable")
		}
	}
	next := catalog.CloneState(view.State())
	operators := catalog.OperatorIndexEdit{Index: view.State().OperatorNames()}
	procedures := catalog.ProcedureIndexEdit{Index: view.State().ProcedureNames()}
	removedCount := 0
	hasTemporaryNamespace := false
	for a, d := range view.UnseededDescriptors() {
		sharedPeer := false
		switch shared := d.(type) {
		case *catalog.Subscription:
			sharedPeer = shared.Database != view.CatalogOwner().DatabaseAddress()
		case *catalog.ReplicationOrigin:
			if subscription, ok := view.Get(shared.Subscription).(*catalog.Subscription); ok {
				sharedPeer = subscription.Database != view.CatalogOwner().DatabaseAddress()
			}
		}
		ns, isNamespace := d.(*catalog.Namespace)
		if isNamespace && ns.Temporary != (ids.SessionToken{}) {
			hasTemporaryNamespace = true
		}
		nsAddr := d.Namespace()
		var parent *catalog.Namespace
		var hasParent bool
		if nsAddr != (ids.ObjectAddress{}) &&
			nsAddr.ObjectID != ids.PGCatalogNamespaceOID &&
			nsAddr.ObjectID != ids.PublicNamespaceOID &&
			nsAddr.ObjectID != ids.PGToastNamespaceOID {
			parent, hasParent = view.Namespace(nsAddr)
		}
		if namespace := catalog.OperatorFamilyNamespace(view, d); namespace != (ids.ObjectAddress{}) &&
			namespace.ObjectID != ids.PGCatalogNamespaceOID &&
			namespace.ObjectID != ids.PublicNamespaceOID &&
			namespace.ObjectID != ids.PGToastNamespaceOID {
			parent, hasParent = view.Namespace(namespace)
		}
		if sharedPeer || !retainTemporary && (isNamespace && ns.Temporary != (ids.SessionToken{}) || hasParent && parent.Temporary != (ids.SessionToken{})) {
			operators.Replace(d, nil)
			procedures.Replace(d, nil)
			next.RemoveDescriptor(a)
			removedCount++
		}
	}
	if removedCount == 0 && !hasTemporaryNamespace {
		return view.WithState(next), nil
	}
	for key, a := range view.Names() {
		var parent *catalog.Namespace
		var hasParent bool
		if !retainTemporary && hasTemporaryNamespace &&
			key.Namespace != (ids.ObjectAddress{}) &&
			key.Namespace.ObjectID != ids.PGCatalogNamespaceOID &&
			key.Namespace.ObjectID != ids.PublicNamespaceOID &&
			key.Namespace.ObjectID != ids.PGToastNamespaceOID {
			parent, hasParent = view.Namespace(key.Namespace)
		}
		if view.Get(a) != nil && next.Get(a) == nil || !retainTemporary && hasParent && parent.Temporary != (ids.SessionToken{}) {
			next.UnbindName(key)
		}
	}
	next.SetOperatorNames(operators.Index)
	next.SetProcedureNames(procedures.Index)
	catalog.PruneNamespaceDefaults(view.State(), next, nil)
	if removedCount != 0 && next.InitialPrivilegeCount() != 0 {
		records := make(map[ids.ObjectAddress]*catalog.InitialPrivilegeRecord, next.InitialPrivilegeCount())
		for address, record := range next.InitialPrivileges() {
			object := address
			object.SubID = 0
			if next.Get(object) != nil {
				records[address] = record
			}
		}
		next.SetInitialPrivileges(records)
	}
	if removedCount != 0 {
		for key := range next.SecurityLabels() {
			object := key.Object
			object.SubID = 0
			if next.Get(object) == nil {
				next.SetSecurityLabel(key, nil)
			}
		}
	}
	return view.WithState(next), nil
}
