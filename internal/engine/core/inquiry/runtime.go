package inquiry

// CatalogRuntime carries the statement host into the catalog-object inquiry
// bodies: its methods implement functions.CatalogInquiryRuntime. With H a
// pointer type it is one pointer wide, so returning it in an interface does
// not allocate.
type CatalogRuntime[H CatalogHost] struct{ Host H }
