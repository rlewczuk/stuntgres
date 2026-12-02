package sqltype

import "fmt"

// extensionType names the extension-provided type a descriptor represents, if any.
type extensionType uint8

const (
	extNone extensionType = iota
	extQueryInt
	extIntbigGkey
	extGiSTStorageKey
	extSeg
	extLquery
	extLtree
	extLtxtquery
	extHstore
	extCube
	extCitext
	extEAN13
	extISBN
	extISBN13
	extISMN
	extISMN13
	extISSN
	extISSN13
	extUPC
)

// installedKind returns the installed kind of d; a nil descriptor has none.
func (d *Descriptor) installedKind() extensionType {
	if d == nil {
		return extNone
	}
	return d.ext
}

// Value.Retag checks the installed kinds in these two orders, before and after its
// enum check.
var (
	retagBeforeEnum = [...]extensionType{
		extHstore, extCitext,
		extEAN13, extISBN, extISBN13, extISMN, extISMN13, extISSN, extISSN13, extUPC,
	}
	retagAfterEnum = [...]extensionType{
		extSeg, extQueryInt, extIntbigGkey, extGiSTStorageKey,
		extLquery, extLtxtquery, extLtree, extCube,
	}
)

// retagInstalled refuses a retag from base type from to base type to that changes
// the installed kind of v, or whose datum that kind cannot hold. It checks the kinds
// of order in turn; the first one that from or to has and that refuses decides the
// error.
func retagInstalled(from, to *Descriptor, v *Value, order []extensionType) error {
	fromKind, toKind := from.installedKind(), to.installedKind()
	if fromKind == extNone && toKind == extNone {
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
func retagInstalledKind(k extensionType, same bool, from, to *Descriptor, v *Value) error {
	datum := !v.null
	switch k {
	case extHstore:
		if !same || from != to || datum && !v.validHstore() {
			return fmt.Errorf("incompatible hstore generation")
		}
	case extCitext:
		if !same || from != to {
			return fmt.Errorf("incompatible citext generation")
		}
	case extEAN13:
		if !same || from != to || datum && !v.validEan13() {
			return fmt.Errorf("incompatible ean13 generation")
		}
	case extISBN:
		if !same || from != to || datum && !v.validIsbn() {
			return fmt.Errorf("incompatible isbn generation")
		}
	case extISBN13:
		if !same || from != to || datum && !v.validIsbn13() {
			return fmt.Errorf("incompatible isbn13 generation")
		}
	case extISMN:
		if !same || from != to || datum && !v.validIsmn() {
			return fmt.Errorf("incompatible ismn generation")
		}
	case extISMN13:
		if !same || from != to || datum && !v.validIsmn13() {
			return fmt.Errorf("incompatible ismn13 generation")
		}
	case extISSN:
		if !same || from != to || datum && !v.validIssn() {
			return fmt.Errorf("incompatible issn generation")
		}
	case extISSN13:
		if !same || from != to || datum && !v.validIssn13() {
			return fmt.Errorf("incompatible issn13 generation")
		}
	case extUPC:
		if !same || from != to || datum && !v.validUpc() {
			return fmt.Errorf("incompatible upc generation")
		}
	case extSeg:
		if !same || datum && !v.seg.valid() {
			return fmt.Errorf("incompatible seg payload")
		}
	case extQueryInt:
		if !same {
			return fmt.Errorf("incompatible query_int declaration")
		}
		if datum && !v.validQueryInt() {
			return fmt.Errorf("invalid query_int payload")
		}
	case extIntbigGkey:
		if !same || datum {
			return fmt.Errorf("incompatible intbig_gkey declaration or payload")
		}
	case extGiSTStorageKey:
		if !same || datum || from.gistKeyLength != to.gistKeyLength {
			return fmt.Errorf("incompatible GiST storage key declaration or payload")
		}
	case extLquery:
		if !same || from != to || datum && !v.validLquery() {
			return fmt.Errorf("incompatible lquery generation or payload")
		}
	case extLtxtquery:
		if !same || from != to || datum && !v.validLtxtquery() {
			return fmt.Errorf("incompatible ltxtquery generation or payload")
		}
	case extLtree:
		if !same || from != to || datum && !v.validLtree() {
			return fmt.Errorf("incompatible ltree generation or payload")
		}
	case extCube:
		if !same || datum && !v.validCube() {
			return fmt.Errorf("incompatible cube payload")
		}
	}
	return nil
}
