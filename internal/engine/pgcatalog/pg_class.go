package pgcatalog

import (
	"fmt"
	"math"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/sqltype"
)

// ClassOID is pg_class.
const ClassOID ids.OID = 1259

// REL_18_6 catalog headers declare indexes for these exact represented tables
// (the parents of CatalogIndexDefinitions); pinned PostgreSQL 18.6 confirms
// the flags. This is not the bounded pg_tables summary-inclusion predicate.
func CatalogHasIndexes(oid ids.OID) bool {
	switch oid {
	case 3596: // REL_18_6 pg_seclabel_object_index.
		return true
	case TypeOID,
		1213,
		ShdependOID,
		1249,
		1255,
		1259,
		ids.RoleClassID,
		AuthMembersOID,
		1262,
		2224,
		2396,
		2600,
		AMOID,
		2602,
		2604,
		2605,
		2606,
		2607,
		ids.PolicyClassID,
		ids.TriggerClassID,
		ShseclabelOID,
		2608,
		2609,
		2610,
		2611,
		2612,
		2613,
		2615,
		2616,
		2617,
		2618,
		2964,
		3079,
		3456,
		3501,
		pgRangeOID,
		TransformOID,
		3600,
		TSParserOID,
		TSConfigOID,
		3764,
		ids.ParameterClassID,
		826,
		2603,
		2753,
		ids.EventTriggerClassID,
		ids.ForeignMappingClassID,
		2995:
		return true
	case ids.ForeignWrapperClassID,
		ids.ForeignServerClassID,
		ids.ForeignTableClassID,
		PartitionedTableOID,
		TSConfigMapOID,
		StatisticOID,
		StatisticExtOID,
		StatisticExtDataOID,
		ReplicationOriginOID,
		SubscriptionOID,
		SubscriptionRelOID,
		PublicationOID,
		PublicationNamespaceOID,
		PublicationRelationOID,
		3394:
		return true
	}
	return false
}

// catalogRelation describes execution, not PostgreSQL relation kind. Keep this
// classification separate from virtualView, which controls source dispatch.
func ClassKind(view catalog.Read, relation *catalog.Relation) string {
	switch relation.RelationKind {
	case catalog.ForeignRelation:
		return "f"
	case catalog.SequenceRelation:
		return "S"
	case catalog.ViewRelation:
		return "v"
	case catalog.MaterializedViewRelation:
		return "m"
	case catalog.CompositeRelation:
		return "c"
	case catalog.PartitionedRelation:
		return "p"
	case catalog.IndexRelation:
		if parent, ok := view.Relation(relation.SQLIndex.Parent); ok && parent.Partition != nil {
			return "I"
		}
		return "i"
	case catalog.CatalogRelation:
		if relation.CatalogView {
			return "v"
		}
	}
	return "r"
}

func ClassPersistence(catalog catalog.Read, relation *catalog.Relation) string {
	if relation.SQLIndex != nil {
		if parent, ok := catalog.Relation(relation.SQLIndex.Parent); ok {
			relation = parent
		}
	}
	if relation.Sequence != nil {
		switch relation.Sequence.Persistence {
		case "temporary":
			return "t"
		case "unlogged":
			return "u"
		}
	}
	if namespace, ok := catalog.Namespace(relation.Namespace()); ok && namespace.Temporary != (ids.SessionToken{}) {
		return "t"
	}
	if relation.Persistence == "unlogged" {
		return "u"
	}
	return "p"
}

const asciiBytes = "\x00\x01\x02\x03\x04\x05\x06\x07\x08\x09\x0a\x0b\x0c\x0d\x0e\x0f" +
	"\x10\x11\x12\x13\x14\x15\x16\x17\x18\x19\x1a\x1b\x1c\x1d\x1e\x1f" +
	" !\"#$%&'()*+,-./0123456789:;<=>?@" +
	"ABCDEFGHIJKLMNOPQRSTUVWXYZ[\\]^_`" +
	"abcdefghijklmnopqrstuvwxyz{|}~\x7f"

func asciiByteString(b byte) string {
	if b < 128 {
		return asciiBytes[b : b+1]
	}
	return string(b)
}

type classACLCache struct {
	entries [2]authorization.ACLEntry
	values  [2]sqltype.Value
	count   int
}

func (c *classACLCache) lookup(owner *catalog.Owner, roles authorization.Read, array *sqltype.Descriptor, acl authorization.ACLValue) (sqltype.Value, error) {
	if c == nil || !acl.Explicit || len(acl.Entries) != 1 {
		return ClassACL(owner, roles, array, acl)
	}
	entry := acl.Entries[0]
	for i := range c.count {
		if c.entries[i] == entry {
			return c.values[i], nil
		}
	}
	val, err := ClassACL(owner, roles, array, acl)
	if err != nil {
		return sqltype.Value{}, err
	}
	if c.count < len(c.entries) {
		c.entries[c.count] = entry
		c.values[c.count] = val
		c.count++
	}
	return val, nil
}

func ClassRow(in Input, relation *catalog.Relation) ([]sqltype.Value, error) {
	hasTriggers := relation.HasTriggers()
	if !hasTriggers {
		for fact := range catalog.ForeignKeyTriggerFacts(in.Catalog) {
			if fact.Relation == relation.Address() {
				hasTriggers = true
				break
			}
		}
	}
	row := make([]sqltype.Value, 34)
	if err := fillClassRow(row, in, relation, hasTriggers, nil); err != nil {
		return nil, err
	}
	return row, nil
}

func fillClassRow(row []sqltype.Value, in Input, relation *catalog.Relation, hasTriggers bool, aclCache *classACLCache) error {
	ctx, view, roles, source := in.Context, in.Catalog, in.Roles, in.Source
	var failure error
	checked := func(value sqltype.Value, err error) sqltype.Value {
		if failure == nil {
			failure = err
		}
		return value
	}
	oid := func(i int, n uint32) sqltype.Value { return checked(sqltype.OIDValue(source.Columns[i].Usage.Type, n)) }
	integer := func(i int, n int64) sqltype.Value { return checked(sqltype.Integer(source.Columns[i].Usage.Type, n)) }
	text := func(i int, s string) sqltype.Value { return sqltype.String(source.Columns[i].Usage.Type, s) }
	boolean := func(i int, b bool) sqltype.Value { return sqltype.Boolean(source.Columns[i].Usage.Type, b) }
	kind := ClassKind(view, relation)
	method := uint32(0)
	if relation.RelationKind == catalog.TableRelation || kind == "m" || kind == "p" {
		method = uint32(relation.TableMethod)
	}
	if relation.RelationKind == catalog.CatalogRelation && kind == "r" {
		method = 2
	}
	if relation.SQLIndex != nil {
		method = uint32(relation.SQLIndex.MethodIdentity())
	}
	shared := catalog.SharedRelation(relation)
	tablespace := uint32(0)
	if shared {
		tablespace = 1664
	}
	tuples := float64(-1)
	pages := int64(0)
	allVisible, allFrozen := int64(0), int64(0)
	if kind == "S" {
		tuples = 1
	}
	frozenXID := uint32(0)
	if in.Runtime != nil {
		if fact, ok := in.Runtime.Maintenance(relation.Address()); ok {
			if fact.Scanned {
				tuples = float64(fact.Tuples)
			}
			if relation.Partition != nil && fact.InheritedScanned {
				tuples = fact.InheritedTuples
			}
			if fact.ForeignAnalyzed {
				tuples = fact.ForeignRows
				pages = int64(min(float64(2147483647), fact.ForeignPages))
			}
			frozenXID = uint32(fact.FrozenXID)
			imported := fact.Imported
			if imported.Mask&storage.RelationPages != 0 {
				pages = int64(imported.Pages)
			}
			if imported.Mask&storage.RelationTuples != 0 {
				tuples = float64(imported.Tuples)
			}
			if imported.Mask&storage.RelationAllVisible != 0 {
				allVisible = int64(imported.AllVisible)
			}
			if imported.Mask&storage.RelationAllFrozen != 0 {
				allFrozen = int64(imported.AllFrozen)
			}
		}
	}
	replica := asciiByteString(byte(relation.EffectiveReplicaIdentity()))
	acl, err := aclCache.lookup(in.CatalogOwner, roles, source.Columns[31].Usage.Type, relation.Security.ACL)
	if err != nil {
		return err
	}
	options := sqltype.Null(source.Columns[32].Usage.Type)
	if relation.View != nil && len(relation.View.Options()) != 0 {
		viewOptions := relation.View.Options()
		elements := make([]sqltype.Value, len(viewOptions))
		for i, option := range viewOptions {
			elements[i] = sqltype.String(options.Type().Element(), option)
		}
		options = checked(sqltype.OwnedArrayValue(options.Type(), []sqltype.ArrayDimension{{Lower: 1, Length: int32(len(elements))}}, elements))
	}
	if relation.RelationKind == catalog.CatalogRelation &&
		relation.VirtualView &&
		relation.Namespace().ObjectID == ids.PGCatalogNamespaceOID &&
		(relation.Address().ObjectID == StatsOID || relation.Address().ObjectID == StatsExtOID || relation.Address().ObjectID == StatsExtExprsOID) {
		options = checked(
			sqltype.OwnedArrayValue(
				options.Type(),
				[]sqltype.ArrayDimension{{Lower: 1, Length: 1}},
				[]sqltype.Value{sqltype.String(options.Type().Element(), "security_barrier=true")},
			),
		)
	}
	if len(relation.StorageOptions.Base) != 0 {
		elements := make([]sqltype.Value, len(relation.StorageOptions.Base))
		for i, option := range relation.StorageOptions.Base {
			elements[i] = sqltype.String(options.Type().Element(), option.Name+"="+option.Text)
		}
		options = checked(sqltype.OwnedArrayValue(options.Type(), []sqltype.ArrayDimension{{Lower: 1, Length: int32(len(elements))}}, elements))
	}
	bound := sqltype.Null(source.Columns[33].Usage.Type)
	if relation.Membership != nil {
		parent, ok := view.Relation(relation.Membership.Parent)
		if !ok || parent.Partition == nil ||
			relation.Membership.Strategy != parent.Partition.Strategy ||
			relation.Membership.ReleaseTree.RecipeKind() != sqltype.NodeTreeRecipePartition {
			return fmt.Errorf("stuntgres: invalid captured partition bound owner")
		}
		bound = checked(sqltype.Tree(bound.Type(), partitionBoundTree{membership: relation.Membership, keys: parent.Partition.Keys}))
	}
	row[0] = oid(0, uint32(relation.Address().ObjectID))
	row[1] = text(1, relation.Name())
	row[2] = oid(2, uint32(relation.Namespace().ObjectID))
	row[3] = oid(3, uint32(relation.RowType))
	row[4] = oid(4, uint32(relation.OfType.ObjectID))
	row[5] = oid(5, uint32(relation.Owner.ID()))
	row[6] = oid(6, method)
	row[7] = oid(7, uint32(relation.EffectiveStorageLocator(view)))
	row[8] = oid(8, tablespace)
	row[9] = integer(9, pages)
	row[10] = checked(sqltype.Float(source.Columns[10].Usage.Type, tuples))
	row[11] = integer(11, allVisible)
	row[12] = integer(12, allFrozen)
	row[13] = oid(13, 0)
	row[14] = boolean(14, relation.History.HasIndexes)
	row[15] = boolean(15, shared)
	row[16] = text(16, ClassPersistence(view, relation))
	row[17] = text(17, kind)
	row[18] = integer(18, int64(relation.ColumnMeta.HighWater))
	row[19] = integer(19, int64(len(relation.Constraints.Check)))
	row[20] = boolean(20, relation.HasRules() || relation.View != nil || relation.RelationKind == catalog.CatalogRelation && kind == "v")
	row[21] = boolean(21, hasTriggers)
	row[22] = boolean(22, relation.History.HasSubclasses)
	row[23] = boolean(23, relation.Security.RLSEnabled)
	row[24] = boolean(24, relation.Security.RLSForced)
	row[25] = boolean(25, relation.RelationKind != catalog.MaterializedViewRelation || relation.Populated)
	row[26] = text(26, replica)
	row[27] = boolean(27, relation.Membership != nil || relation.SQLIndex != nil && relation.SQLIndex.PartitionParent != (ids.ObjectAddress{}))
	row[28] = oid(28, 0)
	row[29] = checked(sqltype.XIDValue(source.Columns[29].Usage.Type, frozenXID))
	row[30] = checked(sqltype.XIDValue(source.Columns[30].Usage.Type, 0))
	row[31] = acl
	row[32] = options
	row[33] = bound
	if err := ctx.Err(); err != nil {
		return err
	}
	return failure
}

// ClassACL encodes a stored ACL as an aclitem[] cell; an absent ACL is NULL.
func ClassACL(owner *catalog.Owner, roles authorization.Read, array *sqltype.Descriptor, acl authorization.ACLValue) (sqltype.Value, error) {
	if !acl.Explicit {
		return sqltype.Null(array), nil
	}
	if !roles.BelongsTo(owner.Principals) {
		return sqltype.Value{}, fmt.Errorf("stuntgres: foreign catalog ACL authority")
	}
	var elements []sqltype.Value
	if len(acl.Entries) != 0 {
		elements = make([]sqltype.Value, len(acl.Entries))
	}
	for i, entry := range acl.Entries {
		if _, err := roles.Descriptor(entry.Grantor); err != nil {
			return sqltype.Value{}, err
		}
		if entry.Grantor.ID() > math.MaxUint32 {
			return sqltype.Value{}, fmt.Errorf("stuntgres: unrepresentable ACL grantor")
		}
		grantee := uint32(0)
		if !entry.Grantee.Public {
			if _, err := roles.Descriptor(entry.Grantee.Role); err != nil {
				return sqltype.Value{}, err
			}
			if entry.Grantee.Role.ID() > math.MaxUint32 {
				return sqltype.Value{}, fmt.Errorf("stuntgres: unrepresentable ACL grantee")
			}
			grantee = uint32(entry.Grantee.Role.ID())
		}
		mask, err := authorization.ACLItemBits(entry.Privileges)
		if err != nil {
			return sqltype.Value{}, err
		}
		options, err := authorization.ACLItemBits(entry.GrantOptions)
		if err != nil {
			return sqltype.Value{}, err
		}
		elements[i], err = sqltype.ACLItemValue(array.Element(), owner.ACLAuthority, grantee, uint32(entry.Grantor.ID()), mask, options)
		if err != nil {
			return sqltype.Value{}, err
		}
	}
	var dimensions []sqltype.ArrayDimension
	if len(elements) != 0 {
		dimensions = []sqltype.ArrayDimension{{Lower: 1, Length: int32(len(elements))}}
	}
	return sqltype.OwnedArrayValue(array, dimensions, elements)
}
