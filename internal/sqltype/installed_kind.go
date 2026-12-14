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
	switch d.installedKind() {
	case installedQueryInt:
		return QueryInt(id, name, declaration)
	case installedIntbigGkey:
		return IntbigGkey(id, name, declaration)
	case installedGtrgm:
		return Gtrgm(id, name, declaration)
	case installedGiSTStorageKey:
		return GiSTStorageKey(id, name, declaration, d.gistKeyLength)
	case installedGhstore:
		return Ghstore(id, name, declaration)
	case installedLtreeGiST:
		return LtreeGiST(id, name, declaration)
	case installedSeg:
		return Seg(id, name, declaration)
	case installedLquery:
		return Lquery(id, name, declaration)
	case installedLtree:
		return Ltree(id, name, declaration)
	case installedLtxtquery:
		return Ltxtquery(id, name, declaration)
	case installedHstore:
		return Hstore(id, name, declaration)
	case installedCube:
		return Cube(id, name, declaration)
	case installedCitext:
		return Citext(id, name, declaration)
	case installedEAN13:
		return Ean13(id, name, declaration)
	case installedISBN:
		return Isbn(id, name, declaration)
	case installedISBN13:
		return Isbn13(id, name, declaration)
	case installedISMN:
		return Ismn(id, name, declaration)
	case installedISMN13:
		return Ismn13(id, name, declaration)
	case installedISSN:
		return Issn(id, name, declaration)
	case installedISSN13:
		return Issn13(id, name, declaration)
	case installedUPC:
		return Upc(id, name, declaration)
	case installedVector:
		return Vector(id, name, declaration)
	case installedHalfvec:
		return Halfvec(id, name, declaration)
	case installedSparsevec:
		return Sparsevec(id, name, declaration)
	}
	return nil, fmt.Errorf("stuntgres: not an installed scalar type")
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
			if err := retagInstalledKind(k, fromKind == toKind, from, to, v); err != nil {
				return err
			}
		}
	}
	return nil
}

// retagInstalledKind applies the retag rule of kind k; same reports that from and to
// both have kind k.
func retagInstalledKind(k installedKind, same bool, from, to *Descriptor, v *Value) error {
	datum := !v.null
	switch k {
	case installedHstore:
		if !same || from != to || datum && !v.validHstore() {
			return fmt.Errorf("incompatible hstore generation")
		}
	case installedCitext:
		if !same || from != to {
			return fmt.Errorf("incompatible citext generation")
		}
	case installedEAN13:
		if !same || from != to || datum && !v.validEan13() {
			return fmt.Errorf("incompatible ean13 generation")
		}
	case installedISBN:
		if !same || from != to || datum && !v.validIsbn() {
			return fmt.Errorf("incompatible isbn generation")
		}
	case installedISBN13:
		if !same || from != to || datum && !v.validIsbn13() {
			return fmt.Errorf("incompatible isbn13 generation")
		}
	case installedISMN:
		if !same || from != to || datum && !v.validIsmn() {
			return fmt.Errorf("incompatible ismn generation")
		}
	case installedISMN13:
		if !same || from != to || datum && !v.validIsmn13() {
			return fmt.Errorf("incompatible ismn13 generation")
		}
	case installedISSN:
		if !same || from != to || datum && !v.validIssn() {
			return fmt.Errorf("incompatible issn generation")
		}
	case installedISSN13:
		if !same || from != to || datum && !v.validIssn13() {
			return fmt.Errorf("incompatible issn13 generation")
		}
	case installedUPC:
		if !same || from != to || datum && !v.validUpc() {
			return fmt.Errorf("incompatible upc generation")
		}
	case installedVector:
		if !same || from != to || datum && !v.validVector() {
			return fmt.Errorf("incompatible vector generation or payload")
		}
	case installedHalfvec:
		if !same || from != to || datum && !v.validHalfvec() {
			return fmt.Errorf("incompatible halfvec generation or payload")
		}
	case installedSparsevec:
		if !same || from != to || datum && !v.validSparsevec() {
			return fmt.Errorf("incompatible sparsevec generation or payload")
		}
	case installedSeg:
		if !same || datum && !v.installed.seg.valid() {
			return fmt.Errorf("incompatible seg payload")
		}
	case installedQueryInt:
		if !same {
			return fmt.Errorf("incompatible query_int declaration")
		}
		if datum && !v.validQueryInt() {
			return fmt.Errorf("invalid query_int payload")
		}
	case installedIntbigGkey:
		if !same || datum {
			return fmt.Errorf("incompatible intbig_gkey declaration or payload")
		}
	case installedGtrgm:
		if !same || datum {
			return fmt.Errorf("incompatible gtrgm declaration or payload")
		}
	case installedGiSTStorageKey:
		if !same || datum || from.gistKeyLength != to.gistKeyLength {
			return fmt.Errorf("incompatible GiST storage key declaration or payload")
		}
	case installedGhstore:
		if !same || datum {
			return fmt.Errorf("incompatible ghstore declaration or payload")
		}
	case installedLtreeGiST:
		if !same || from != to || datum {
			return fmt.Errorf("incompatible ltree_gist generation or payload")
		}
	case installedLquery:
		if !same || from != to || datum && !v.validLquery() {
			return fmt.Errorf("incompatible lquery generation or payload")
		}
	case installedLtxtquery:
		if !same || from != to || datum && !v.validLtxtquery() {
			return fmt.Errorf("incompatible ltxtquery generation or payload")
		}
	case installedLtree:
		if !same || from != to || datum && !v.validLtree() {
			return fmt.Errorf("incompatible ltree generation or payload")
		}
	case installedCube:
		if !same || datum && !v.validCube() {
			return fmt.Errorf("incompatible cube payload")
		}
	}
	return nil
}

// installedPayloads is the datum of an installed scalar value: only the field
// of its kind is set.
type installedPayloads struct {
	queryInt  *queryIntPayload
	seg       SegDatum
	lquery    *lqueryPayload
	ltree     *ltreePayload
	ltxtquery *ltxtqueryPayload
	hstore    *hstorePayload
	cube      *cubePayload
	vector    *VectorDatum
	halfvec   *HalfvecDatum
	sparsevec *SparsevecDatum
}
