package sqltype

import "fmt"

// installedKind names the installed scalar type a descriptor stands for, if any.
type installedKind uint8

const (
	notInstalled installedKind = iota
	installedQueryInt
	installedIntbigGkey
	installedGtrgm
	installedGiSTStorageKey
	installedGhstore
	installedLtreeGiST
	installedSeg
	installedLquery
	installedLtree
	installedLtxtquery
	installedHstore
	installedCube
	installedCitext
	installedEAN13
	installedISBN
	installedISBN13
	installedISMN
	installedISMN13
	installedISSN
	installedISSN13
	installedUPC
	installedVector
	installedHalfvec
	installedSparsevec
	installedKindCount
)

// installedKind returns the installed kind of d; a nil descriptor has none.
func (d *Descriptor) installedKind() installedKind {
	if d == nil {
		return notInstalled
	}
	return d.installed
}

// IsInstalledScalar reports whether d is a scalar type installed by an extension
// (a domain over one is not). It names a scalar kernel family, never catalog
// ownership or permission authority: catalog's canonical cohort owner
// authenticates the exact descriptor and original helper association.
func (d *Descriptor) IsInstalledScalar() bool { return d.installedKind() != notInstalled }

// WithIdentity returns a fresh descriptor of d's installed scalar kind under the
// given identity, name and declaration. A GiST storage key keeps its length.
func (d *Descriptor) WithIdentity(id ID, name, declaration string) (*Descriptor, error) {
	if d.installedKind() == installedGiSTStorageKey {
		return GiSTStorageKey(id, name, declaration, d.gistKeyLength)
	}
	c := d.installedCodec()
	if c == nil || c.construct == nil {
		return nil, fmt.Errorf("stuntgres: not an installed scalar type")
	}
	return c.construct(id, name, declaration)
}

// Value.Retag checks the installed kinds in these two orders, before and after its
// enum check.
var (
	retagBeforeEnum = [...]installedKind{
		installedHstore, installedCitext,
		installedEAN13, installedISBN, installedISBN13, installedISMN, installedISMN13, installedISSN, installedISSN13, installedUPC,
		installedVector, installedHalfvec, installedSparsevec,
	}
	retagAfterEnum = [...]installedKind{
		installedSeg, installedQueryInt, installedIntbigGkey, installedGtrgm, installedGiSTStorageKey, installedGhstore, installedLtreeGiST,
		installedLquery, installedLtxtquery, installedLtree, installedCube,
	}
)

// retagInstalled refuses a retag from base type from to base type to that changes
// the installed kind of v, or whose datum that kind cannot hold. It checks the kinds
// of order in turn; the first one that from or to has and that refuses decides the
// error.
func retagInstalled(from, to *Descriptor, v *Value, order []installedKind) error {
	fromKind, toKind := from.installedKind(), to.installedKind()
	if fromKind == notInstalled && toKind == notInstalled {
		return nil
	}
	for _, k := range order {
		if fromKind == k || toKind == k {
			if err := retagInstalledKind(k, fromKind == toKind, from, to, *v); err != nil {
				return err
			}
		}
	}
	return nil
}

// retagInstalledKind applies the retag rule of kind k; same reports that from and to
// both have kind k.
func retagInstalledKind(k installedKind, same bool, from, to *Descriptor, v Value) error {
	return installedCodecs[k].retag(same, from, to, v)
}

func retagQueryInt(same bool, from, to *Descriptor, v Value) error {
	datum := !v.null
	if !same {
		return fmt.Errorf("incompatible query_int declaration")
	}
	if datum && !v.validQueryInt() {
		return fmt.Errorf("invalid query_int payload")
	}
	return nil
}
func retagIntbigGkey(same bool, from, to *Descriptor, v Value) error {
	datum := !v.null
	if !same || datum {
		return fmt.Errorf("incompatible intbig_gkey declaration or payload")
	}
	return nil
}
func retagGtrgm(same bool, from, to *Descriptor, v Value) error {
	datum := !v.null
	if !same || datum {
		return fmt.Errorf("incompatible gtrgm declaration or payload")
	}
	return nil
}
func retagGiSTStorageKey(same bool, from, to *Descriptor, v Value) error {
	datum := !v.null
	if !same || datum || from.gistKeyLength != to.gistKeyLength {
		return fmt.Errorf("incompatible GiST storage key declaration or payload")
	}
	return nil
}
func retagGhstore(same bool, from, to *Descriptor, v Value) error {
	datum := !v.null
	if !same || datum {
		return fmt.Errorf("incompatible ghstore declaration or payload")
	}
	return nil
}
func retagLtreeGiST(same bool, from, to *Descriptor, v Value) error {
	datum := !v.null
	if !same || from != to || datum {
		return fmt.Errorf("incompatible ltree_gist generation or payload")
	}
	return nil
}
func retagSeg(same bool, from, to *Descriptor, v Value) error {
	datum := !v.null
	if !same || datum && !v.segPayload().valid() {
		return fmt.Errorf("incompatible seg payload")
	}
	return nil
}
func retagLquery(same bool, from, to *Descriptor, v Value) error {
	datum := !v.null
	if !same || from != to || datum && !v.validLquery() {
		return fmt.Errorf("incompatible lquery generation or payload")
	}
	return nil
}
func retagLtree(same bool, from, to *Descriptor, v Value) error {
	datum := !v.null
	if !same || from != to || datum && !v.validLtree() {
		return fmt.Errorf("incompatible ltree generation or payload")
	}
	return nil
}
func retagLtxtquery(same bool, from, to *Descriptor, v Value) error {
	datum := !v.null
	if !same || from != to || datum && !v.validLtxtquery() {
		return fmt.Errorf("incompatible ltxtquery generation or payload")
	}
	return nil
}
func retagHstore(same bool, from, to *Descriptor, v Value) error {
	datum := !v.null
	if !same || from != to || datum && !v.validHstore() {
		return fmt.Errorf("incompatible hstore generation")
	}
	return nil
}
func retagCube(same bool, from, to *Descriptor, v Value) error {
	datum := !v.null
	if !same || datum && !v.validCube() {
		return fmt.Errorf("incompatible cube payload")
	}
	return nil
}
func retagCitext(same bool, from, to *Descriptor, v Value) error {
	if !same || from != to {
		return fmt.Errorf("incompatible citext generation")
	}
	return nil
}
func retagEan13(same bool, from, to *Descriptor, v Value) error {
	datum := !v.null
	if !same || from != to || datum && !v.validEan13() {
		return fmt.Errorf("incompatible ean13 generation")
	}
	return nil
}
func retagIsbn(same bool, from, to *Descriptor, v Value) error {
	datum := !v.null
	if !same || from != to || datum && !v.validIsbn() {
		return fmt.Errorf("incompatible isbn generation")
	}
	return nil
}
func retagIsbn13(same bool, from, to *Descriptor, v Value) error {
	datum := !v.null
	if !same || from != to || datum && !v.validIsbn13() {
		return fmt.Errorf("incompatible isbn13 generation")
	}
	return nil
}
func retagIsmn(same bool, from, to *Descriptor, v Value) error {
	datum := !v.null
	if !same || from != to || datum && !v.validIsmn() {
		return fmt.Errorf("incompatible ismn generation")
	}
	return nil
}
func retagIsmn13(same bool, from, to *Descriptor, v Value) error {
	datum := !v.null
	if !same || from != to || datum && !v.validIsmn13() {
		return fmt.Errorf("incompatible ismn13 generation")
	}
	return nil
}
func retagIssn(same bool, from, to *Descriptor, v Value) error {
	datum := !v.null
	if !same || from != to || datum && !v.validIssn() {
		return fmt.Errorf("incompatible issn generation")
	}
	return nil
}
func retagIssn13(same bool, from, to *Descriptor, v Value) error {
	datum := !v.null
	if !same || from != to || datum && !v.validIssn13() {
		return fmt.Errorf("incompatible issn13 generation")
	}
	return nil
}
func retagUpc(same bool, from, to *Descriptor, v Value) error {
	datum := !v.null
	if !same || from != to || datum && !v.validUpc() {
		return fmt.Errorf("incompatible upc generation")
	}
	return nil
}
func retagVector(same bool, from, to *Descriptor, v Value) error {
	datum := !v.null
	if !same || from != to || datum && !v.validVector() {
		return fmt.Errorf("incompatible vector generation or payload")
	}
	return nil
}
func retagHalfvec(same bool, from, to *Descriptor, v Value) error {
	datum := !v.null
	if !same || from != to || datum && !v.validHalfvec() {
		return fmt.Errorf("incompatible halfvec generation or payload")
	}
	return nil
}
func retagSparsevec(same bool, from, to *Descriptor, v Value) error {
	datum := !v.null
	if !same || from != to || datum && !v.validSparsevec() {
		return fmt.Errorf("incompatible sparsevec generation or payload")
	}
	return nil
}
