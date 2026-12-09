package extension

import (
	"fmt"
	"strconv"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
)

// The index slice follows the original 26 slots, without changing any scalar
// role. The generated array and the auxiliary family rows are not recipe slots.
const (
	PgTrgmGtrgmTypeSlot = pgTrgmOperatorEnd + iota
	PgTrgmGtrgmInputSlot
	PgTrgmGtrgmOutputSlot
	pgTrgmGistConsistent
	pgTrgmGistDistance
	pgTrgmGistCompress
	pgTrgmGistDecompress
	pgTrgmGistPenalty
	pgTrgmGistPicksplit
	pgTrgmGistUnion
	pgTrgmGistSame
	pgTrgmGistFamily
	pgTrgmGistClass
	pgTrgmGinExtractValue
	pgTrgmGinExtractQuery
	pgTrgmGinConsistent
	pgTrgmGinFamily
	pgTrgmGinClass
	pgTrgmGinTriconsistent
	pgTrgmGistOptions
	PgTrgmMemberCount
)

const (
	pgTrgmText              = 25
	pgTrgmFloatFamily       = 1970
	pgTrgmComparator        = 351
	pgTrgmFamilyMemberCount = 33
)

type pgTrgmIndexProcedure struct {
	name      string
	signature catalog.ProcedureSignature
	result    ids.OID
}

var pgTrgmIndexProcedures = [...]pgTrgmIndexProcedure{
	PgTrgmGtrgmInputSlot - PgTrgmGtrgmInputSlot:   {"gtrgm_in", "2275", 0},
	PgTrgmGtrgmOutputSlot - PgTrgmGtrgmInputSlot:  {"gtrgm_out", "", 2275},
	pgTrgmGistConsistent - PgTrgmGtrgmInputSlot:   {"gtrgm_consistent", "2281,25,21,26,2281", 16},
	pgTrgmGistDistance - PgTrgmGtrgmInputSlot:     {"gtrgm_distance", "2281,25,21,26,2281", 701},
	pgTrgmGistCompress - PgTrgmGtrgmInputSlot:     {"gtrgm_compress", "2281", 2281},
	pgTrgmGistDecompress - PgTrgmGtrgmInputSlot:   {"gtrgm_decompress", "2281", 2281},
	pgTrgmGistPenalty - PgTrgmGtrgmInputSlot:      {"gtrgm_penalty", "2281,2281,2281", 2281},
	pgTrgmGistPicksplit - PgTrgmGtrgmInputSlot:    {"gtrgm_picksplit", "2281,2281", 2281},
	pgTrgmGistUnion - PgTrgmGtrgmInputSlot:        {"gtrgm_union", "2281,2281", 0},
	pgTrgmGistSame - PgTrgmGtrgmInputSlot:         {"gtrgm_same", "", 2281},
	pgTrgmGinExtractValue - PgTrgmGtrgmInputSlot:  {"gin_extract_value_trgm", "25,2281", 2281},
	pgTrgmGinExtractQuery - PgTrgmGtrgmInputSlot:  {"gin_extract_query_trgm", "25,2281,21,2281,2281,2281,2281", 2281},
	pgTrgmGinConsistent - PgTrgmGtrgmInputSlot:    {"gin_trgm_consistent", "2281,21,25,23,2281,2281,2281,2281", 16},
	pgTrgmGinTriconsistent - PgTrgmGtrgmInputSlot: {"gin_trgm_triconsistent", "2281,21,25,23,2281,2281,2281", 18},
	pgTrgmGistOptions - PgTrgmGtrgmInputSlot:      {"gtrgm_options", "2281", 2278},
}

func pgTrgmIndexProcedureAt(slot int) (pgTrgmIndexProcedure, bool) {
	i := slot - PgTrgmGtrgmInputSlot
	if i < 0 || i >= len(pgTrgmIndexProcedures) {
		return pgTrgmIndexProcedure{}, false
	}
	spec := pgTrgmIndexProcedures[i]
	return spec, spec.name != ""
}

// Symbolic remap also runs on canonical declarations, which have no Origin.
// These spellings select a formal-type remap only; they confer no authority.
func pgTrgmProcedureUsesKeyType(d *catalog.Procedure) bool {
	if d.Implementation != StockPgTrgm {
		return false
	}
	switch d.Display.Source {
	case "gtrgm_in", "gtrgm_out", "gtrgm_union", "gtrgm_same":
		return true
	}
	return false
}

func (s pgTrgmIndexProcedure) usesKeyType() bool { return s.result == 0 || s.signature == "" }

func (s pgTrgmIndexProcedure) withKeyType(slot int, key ids.OID) pgTrgmIndexProcedure {
	switch slot {
	case PgTrgmGtrgmInputSlot, pgTrgmGistUnion:
		s.result = key
	case PgTrgmGtrgmOutputSlot:
		s.signature = catalog.ProcedureSignature(strconv.FormatUint(uint64(key), 10))
	case pgTrgmGistSame:
		var buf [26]byte
		signature := strconv.AppendUint(buf[:0], uint64(key), 10)
		signature = append(signature, ',')
		signature = strconv.AppendUint(signature, uint64(key), 10)
		s.signature = catalog.ProcedureSignature(append(signature, ",2281"...))
	}
	return s
}

type pgTrgmSupportRecipe struct {
	slot     int
	internal bool
}

type pgTrgmClassRecipe struct {
	name                  string
	familySlot, classSlot int
	method                ids.OID
	native                catalog.NativeAccessMethod
	support               [11]pgTrgmSupportRecipe
}

var pgTrgmGist = pgTrgmClassRecipe{
	name: "gist_trgm_ops", familySlot: pgTrgmGistFamily, classSlot: pgTrgmGistClass,
	method: 783, native: catalog.GistAccessMethod,
	support: [11]pgTrgmSupportRecipe{
		1: {pgTrgmGistConsistent, true}, 2: {pgTrgmGistUnion, true},
		3: {pgTrgmGistCompress, false}, 4: {pgTrgmGistDecompress, false}, 5: {pgTrgmGistPenalty, true},
		6: {pgTrgmGistPicksplit, true}, 7: {pgTrgmGistSame, true}, 8: {pgTrgmGistDistance, false},
		10: {pgTrgmGistOptions, false},
	},
}

var pgTrgmGin = pgTrgmClassRecipe{
	name: "gin_trgm_ops", familySlot: pgTrgmGinFamily, classSlot: pgTrgmGinClass,
	method: 2742, native: catalog.GinAccessMethod,
	support: [11]pgTrgmSupportRecipe{
		1: {-1, false}, 2: {pgTrgmGinExtractValue, true}, 3: {pgTrgmGinExtractQuery, true},
		4: {pgTrgmGinConsistent, false}, 6: {pgTrgmGinTriconsistent, false},
	},
}

func (s *pgTrgmClassRecipe) storage(members []ids.ObjectAddress) ids.OID {
	if s.native == catalog.GinAccessMethod {
		return 23
	}
	return members[PgTrgmGtrgmTypeSlot].ObjectID
}

func (r pgTrgmSupportRecipe) function(members []ids.ObjectAddress) ids.OID {
	if r.slot < 0 {
		return pgTrgmComparator
	}
	return members[r.slot].ObjectID
}

func (r pgTrgmSupportRecipe) owner(class ids.ObjectAddress) ids.ObjectAddress {
	if r.internal {
		return class
	}
	return ids.ObjectAddress{}
}

type pgTrgmStrategyRecipe struct {
	member            int // Offset in the original operator slice, when builtin is zero.
	builtin, function ids.OID
	name              string
	purpose           byte
}

var pgTrgmStrategies = [12]pgTrgmStrategyRecipe{
	1:  {member: 0, purpose: 's'},
	2:  {member: 5, purpose: 'o'},
	3:  {builtin: 1209, function: 850, name: "~~", purpose: 's'},
	4:  {builtin: 1627, function: 1633, name: "~~*", purpose: 's'},
	5:  {builtin: 641, function: 1254, name: "~", purpose: 's'},
	6:  {builtin: 1228, function: 1238, name: "~*", purpose: 's'},
	7:  {member: 2, purpose: 's'},
	8:  {member: 7, purpose: 'o'},
	9:  {member: 4, purpose: 's'},
	10: {member: 9, purpose: 'o'},
	11: {builtin: 98, function: 67, name: "=", purpose: 's'},
}

func (r pgTrgmStrategyRecipe) operator(members []ids.ObjectAddress) ids.OID {
	if r.builtin != 0 {
		return r.builtin
	}
	return members[PgTrgmOperatorStart+r.member].ObjectID
}

func (r pgTrgmStrategyRecipe) sortFamily() ids.OID {
	if r.purpose == 'o' {
		return pgTrgmFloatFamily
	}
	return 0
}

// PgTrgmIndexBindings contains immutable current catalog descriptors, indexed
// by released support/strategy numbers. Holes never grant an implementation.
type PgTrgmIndexBindings struct {
	Support    [11]*catalog.OperatorFamilySupport
	Strategies [12]*catalog.OperatorFamilyOperator
}

// PgTrgmClassBindings authenticates the released graph, not a spelling or a
// current extension membership edge. It admits a genuine surviving declaration
// after relabeling, relocation or detachment and never reuses a source pointer.
// Loose supports and strategies that were dropped or replaced stay nil so
// ordinary writes proceed without authenticating noncanonical replacements.
func PgTrgmClassBindings(v catalog.Read, c *catalog.OperatorClass) (PgTrgmIndexBindings, error) {
	return pgTrgmClassBindings(v, c, false)
}

func pgTrgmClassBindings(v catalog.Read, c *catalog.OperatorClass, fresh bool) (PgTrgmIndexBindings, error) {
	invalid := func() (PgTrgmIndexBindings, error) {
		return PgTrgmIndexBindings{}, fmt.Errorf("stuntgres: invalid pg_trgm class binding")
	}
	if v.CatalogOwner() == nil || c == nil || !c.Origin.Valid(c.Address()) || c.InputType != pgTrgmText || c.Default {
		return invalid()
	}
	i := c.Origin.Installation
	if i.Implementation != StockPgTrgm || i.Provider != "pg_trgm" || i.Version != "1.6" ||
		len(i.Members) != PgTrgmMemberCount || (!fresh && len(i.FamilyMembers) != pgTrgmFamilyMemberCount) {
		return invalid()
	}
	var spec *pgTrgmClassRecipe
	switch c.Origin.Declaration {
	case pgTrgmGistClass:
		spec = &pgTrgmGist
	case pgTrgmGinClass:
		spec = &pgTrgmGin
	default:
		return invalid()
	}
	if c.Address().ClassID != ids.OperatorClassCatalogID || c.Method != spec.method || c.StorageType != spec.storage(i.Members) ||
		c.Family != i.Members[spec.familySlot].ObjectID || ValidateProviderHeader(v, c, ids.OperatorClassCatalogID) != nil ||
		catalog.ValidateInstalledClassOrigin(v, c) != nil {
		return invalid()
	}
	method, ok := v.AccessMethod(c.Method)
	if !ok || method.Native != spec.native || !catalog.AccessMethodSeeded(method) || (catalog.AccessMethodProvider{}).Validate(v, method) != nil {
		return invalid()
	}
	family, ok := v.OperatorFamily(i.Members[spec.familySlot])
	if !ok || family.Method != c.Method || !pgTrgmExactOrigin(family, i, spec.familySlot) ||
		ValidateProviderHeader(v, family, ids.OperatorFamilyClassID) != nil || catalog.ValidateInstalledClassOrigin(v, family) != nil {
		return invalid()
	}
	if spec.native == catalog.GistAccessMethod {
		key, ok := v.Type(i.Members[PgTrgmGtrgmTypeSlot])
		if !ok || !pgTrgmExactOrigin(key, i, PgTrgmGtrgmTypeSlot) || ValidateTypeOrigin(v, key) != nil {
			return invalid()
		}
		sort, ok := v.OperatorFamily(ids.ObjectAddress{ClassID: ids.OperatorFamilyClassID, ObjectID: pgTrgmFloatFamily})
		if !ok || sort.Method != 403 || !catalog.OperatorFamilySeeded(sort) || sort.Origin != nil ||
			ValidateProviderHeader(v, sort, ids.OperatorFamilyClassID) != nil {
			return invalid()
		}
	}
	procedureProvider := v.CatalogOwner().Provider(ids.ProcedureClassID)
	operatorProvider := v.CatalogOwner().Provider(ids.OperatorClassID)
	if procedureProvider == nil || operatorProvider == nil {
		return invalid()
	}
	available := func(m catalog.Descriptor) bool {
		if fresh {
			i.FamilyMembers[m.Address()] = m
			return true
		}
		return catalog.SameOperatorFamilyMember(m, i.FamilyMembers[m.Address()])
	}
	var bindings PgTrgmIndexBindings
	for number := int16(1); number <= 12; number++ {
		member, exists := v.FamilySupport(c.Family, pgTrgmText, pgTrgmText, number)
		if int(number) >= len(spec.support) || spec.support[number].slot == 0 {
			if fresh && exists {
				return invalid()
			}
			continue
		}
		r := spec.support[number]
		oid := r.function(i.Members)
		valid := exists && member.Number == number && member.Left == pgTrgmText && member.Right == pgTrgmText &&
			member.Family == c.Family && member.Function == oid && member.InternalOwner == r.owner(c.Address()) && member.CatalogVisible &&
			ValidateProviderHeader(v, member, ids.AccessMethodProcedureClassID) == nil
		if valid {
			procedure, ok := v.Procedure(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: oid})
			valid = ok && procedureProvider.Validate(v, procedure) == nil
			if valid {
				if r.slot < 0 {
					valid = procedure.Builtin != nil && procedure.Builtin.Identity.ID == pgTrgmComparator &&
						procedure.Builtin.Providers&functions.IndexSupportRoutineProvider != 0 && procedure.Origin == nil &&
						procedure.Implementation == nil && procedure.Signature == "23,23" && procedure.Result == 23
				} else {
					valid = pgTrgmExactOrigin(procedure, i, r.slot) && procedure.Implementation == StockPgTrgm
				}
			}
		}
		if valid && available(member) {
			bindings.Support[number] = member
		} else if fresh || r.internal {
			return invalid()
		}
	}
	for number := int16(1); int(number) < len(pgTrgmStrategies); number++ {
		r := pgTrgmStrategies[number]
		member, exists := v.FamilyOperator(c.Family, pgTrgmText, pgTrgmText, number, r.purpose)
		if r.purpose == 'o' && spec.native == catalog.GinAccessMethod {
			if fresh {
				if exists {
					return invalid()
				}
				if _, exists := v.FamilyOperator(c.Family, pgTrgmText, pgTrgmText, number, 's'); exists {
					return invalid()
				}
			}
			continue
		}
		oid := r.operator(i.Members)
		valid := exists && member.Family == c.Family && member.Left == pgTrgmText && member.Right == pgTrgmText &&
			member.Number == number && member.Operator == oid && member.Method == c.Method && member.SortFamily == r.sortFamily() &&
			member.InternalOwner == (ids.ObjectAddress{}) && ValidateProviderHeader(v, member, ids.AccessMethodOperatorClassID) == nil
		if valid {
			operator, ok := v.Operator(ids.ObjectAddress{ClassID: ids.OperatorClassID, ObjectID: oid})
			valid = ok && operator.Left == pgTrgmText && operator.Right == pgTrgmText && operatorProvider.Validate(v, operator) == nil
			if valid {
				if r.builtin != 0 {
					valid = operator.Origin == nil && operator.Namespace() == (ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: ids.PGCatalogNamespaceOID}) &&
						operator.Name() == r.name && operator.Function == r.function && operator.Result == 16
				} else {
					valid = pgTrgmExactOrigin(operator, i, PgTrgmOperatorStart+r.member) &&
						operator.Function == i.Members[pgTrgmOperators[r.member].procedure].ObjectID
				}
			}
		}
		if valid && available(member) {
			bindings.Strategies[number] = member
		} else if fresh {
			return invalid()
		}
	}
	return bindings, nil
}

func pgTrgmExactOrigin(d catalog.Descriptor, i *catalog.Installation, slot int) bool {
	o := catalog.DescriptorOrigin(d)
	return o.Valid(d.Address()) && o.Installation == i && o.Declaration == slot
}
