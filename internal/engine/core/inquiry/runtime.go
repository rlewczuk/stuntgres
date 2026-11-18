package inquiry

// CatalogRuntime carries the statement host into the catalog-object inquiry
// bodies: its methods implement functions.CatalogInquiryRuntime. With H a
// pointer type it is one pointer wide, so returning it in an interface does
// not allocate.
type CatalogRuntime[H CatalogHost] struct{ Host H }

// SessionRuntime carries the statement host into the session and transaction
// inquiry bodies: its methods implement functions.SessionInquiryRuntime and
// functions.TransactionInquiryRuntime. It is one pointer wide like
// CatalogRuntime.
type SessionRuntime[H SessionHost] struct{ Host H }
