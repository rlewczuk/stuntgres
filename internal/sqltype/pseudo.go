package sqltype

// PolymorphicFamily identifies independent signature variables, not value codecs.
// Zero includes the unconstrained builtin "any", which is not polymorphic.
func PolymorphicFamily(id ID) int {
	switch id {
	case AnyElement, AnyArray, AnyNonArray, AnyEnum, AnyRange, AnyMultirange:
		return 1
	case AnyCompatible, AnyCompatibleArray, AnyCompatibleNonArray, AnyCompatibleRange, AnyCompatibleMultirange:
		return 2
	}
	return 0
}

// IsPseudo identifies released pseudo identities without granting execution,
// storage or codec authority to lookup-only descriptors.
func IsPseudo(id ID) bool {
	if PolymorphicFamily(id) != 0 {
		return true
	}
	switch id {
	case Any,
		CString,
		Internal,
		LanguageHandler,
		FDWHandler,
		TableAMHandler,
		IndexAMHandler,
		TSMHandler,
		Record,
		Trigger,
		EventTrigger,
		PgDDLCommand,
		Void,
		Unknown:
		return true
	}
	return false
}

func pseudoPGTypeMetadata(d *Descriptor) (PGTypeMetadata, bool) {
	f := PGTypeMetadata{Kind: "p", Category: "P", Modifier: -1}
	switch d.id {
	case CString:
		f.Input, f.Output, f.Receive, f.Send = 2292, 2293, 2500, 2501
	case Any:
		f.Input, f.Output = 2294, 2295
	case AnyElement:
		f.Input, f.Output = 2312, 2313
	case AnyNonArray:
		f.Input, f.Output = 2777, 2778
	case AnyEnum:
		f.Input, f.Output = 3504, 3505
	case AnyRange:
		f.Input, f.Output = 3832, 3833
	case AnyMultirange:
		f.Input, f.Output = 4229, 4230
	case AnyCompatible:
		f.Input, f.Output = 5086, 5087
	case AnyCompatibleArray:
		f.Input, f.Output, f.Receive, f.Send = 5088, 5089, 5090, 5091
	case AnyCompatibleNonArray:
		f.Input, f.Output = 5092, 5093
	case AnyCompatibleRange:
		f.Input, f.Output = 5094, 5095
	case AnyCompatibleMultirange:
		f.Input, f.Output = 4226, 4227
	case Internal:
		f.Input, f.Output = 2304, 2305
	case LanguageHandler:
		f.Input, f.Output = 2302, 2303
	case FDWHandler:
		f.Input, f.Output = 3116, 3117
	case TableAMHandler:
		f.Input, f.Output = 267, 268
	case IndexAMHandler:
		f.Input, f.Output = 326, 327
	case TSMHandler:
		f.Input, f.Output = 3311, 3312
	case Trigger:
		f.Input, f.Output = 2300, 2301
	case EventTrigger:
		f.Input, f.Output = 3594, 3595
	case PgDDLCommand:
		f.Input, f.Output, f.Receive, f.Send = 86, 87, 88, 90
	default:
		return PGTypeMetadata{}, false
	}
	f.PostgreSQLAttributeFacts = d.AttributeFacts()
	return f, true
}
