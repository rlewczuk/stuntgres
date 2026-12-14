package extension

import "stuntgres/internal/engine/catalog"

// Typed views of a member descriptor's extension implementation. Each returns
// the implementation when it has that concrete type, and nil otherwise, so a
// nil check still asks "was this installed by that extension".

func UnaccentProviderOf(d *catalog.Procedure) *UnaccentProvider {
	p, _ := d.Implementation.(*UnaccentProvider)
	return p
}

func DictIntProviderOf(d *catalog.Procedure) *DictIntProvider {
	p, _ := d.Implementation.(*DictIntProvider)
	return p
}

func DictXsynProviderOf(d *catalog.Procedure) *DictXsynProvider {
	p, _ := d.Implementation.(*DictXsynProvider)
	return p
}

func HstoreProviderOf(d *catalog.Procedure) *hstoreProvider {
	p, _ := d.Implementation.(*hstoreProvider)
	return p
}

func IntarrayProviderOf(d *catalog.Procedure) *intarrayProvider {
	p, _ := d.Implementation.(*intarrayProvider)
	return p
}

func SegProviderOf(d *catalog.Procedure) *SegProvider {
	p, _ := d.Implementation.(*SegProvider)
	return p
}

func LtreeProviderOf(d *catalog.Procedure) *ltreeProvider {
	p, _ := d.Implementation.(*ltreeProvider)
	return p
}

func CubeProviderOf(d *catalog.Procedure) *cubeProvider {
	p, _ := d.Implementation.(*cubeProvider)
	return p
}
func EarthdistanceProviderOf(d *catalog.Procedure) *earthdistanceProvider {
	p, _ := d.Implementation.(*earthdistanceProvider)
	return p
}

func VectorProviderOf(d *catalog.Procedure) *VectorProvider {
	p, _ := d.Implementation.(*VectorProvider)
	return p
}

func CitextProviderOf(d *catalog.Procedure) *citextProvider {
	p, _ := d.Implementation.(*citextProvider)
	return p
}

func IsnProviderOf(d *catalog.Procedure) *IsnProvider {
	p, _ := d.Implementation.(*IsnProvider)
	return p
}

func FuzzystrmatchProviderOf(d *catalog.Procedure) *FuzzystrmatchProvider {
	p, _ := d.Implementation.(*FuzzystrmatchProvider)
	return p
}

func PgcryptoProviderOf(d *catalog.Procedure) *PgcryptoProvider {
	p, _ := d.Implementation.(*PgcryptoProvider)
	return p
}

func IntaggProviderOf(d *catalog.Procedure) *intaggProvider {
	p, _ := d.Implementation.(*intaggProvider)
	return p
}

func UUIDOsspProviderOf(d *catalog.Procedure) *uuidOsspProvider {
	p, _ := d.Implementation.(*uuidOsspProvider)
	return p
}

func SSLInfoProviderOf(d *catalog.Procedure) *SSLInfoProvider {
	p, _ := d.Implementation.(*SSLInfoProvider)
	return p
}

func UnaccentTemplateProviderOf(d *catalog.TSTemplate) *UnaccentProvider {
	p, _ := d.Implementation.(*UnaccentProvider)
	return p
}

func UnaccentDictionaryProviderOf(d *catalog.TSDictionary) *UnaccentProvider {
	p, _ := d.Implementation.(*UnaccentProvider)
	return p
}

func DictIntTemplateProviderOf(d *catalog.TSTemplate) *DictIntProvider {
	p, _ := d.Implementation.(*DictIntProvider)
	return p
}

func DictIntDictionaryProviderOf(d *catalog.TSDictionary) *DictIntProvider {
	p, _ := d.Implementation.(*DictIntProvider)
	return p
}

func DictXsynTemplateProviderOf(d *catalog.TSTemplate) *DictXsynProvider {
	p, _ := d.Implementation.(*DictXsynProvider)
	return p
}

func DictXsynDictionaryProviderOf(d *catalog.TSDictionary) *DictXsynProvider {
	p, _ := d.Implementation.(*DictXsynProvider)
	return p
}
