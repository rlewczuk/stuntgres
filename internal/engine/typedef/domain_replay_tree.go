package typedef

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

const (
	ReplayTreeScalar      = "scalar_expression"
	ReplayTreeList        = "expression_list"
	ReplayTreePolicy      = "policy_expression"
	ReplayTreeTrigger     = "trigger_expression"
	ReplayTreeRewriteQual = "rewrite_qualification"
	ReplayTreeActions     = "rewrite_actions"
	ReplayTreeDeclaration = "declaration_body"
	ReplayTreeProgram     = "routine_program"
	ReplayTreePartition   = "partition_bound"
	ReplayTreeTypeDefault = "type_default"
)

// DomainReplayTree is a private constructor within the existing replay node.
// NativeKey holds only the old native grouping representation. Recipe and
// Constants are the independent semantic inputs to destination byte capture.
type DomainReplayTree struct {
	Owner        string                     `json:"owner"`
	NativeKey    *string                    `json:"native_key"`
	Recipe       *sqltype.NodeTreeRecipe    `json:"recipe"`
	References   []DomainReplayReference    `json:"references,omitempty"`
	Constants    []DomainReplayTreeConstant `json:"constants,omitempty"`
	Presentation *DomainReplayPresentation  `json:"presentation,omitempty"`
}

// Presentation is frozen deparse metadata, never SQL input or exact authority.
// NUL-delimited attnums are presentation slots resolved by the live renderer.
type DomainReplayPresentation struct {
	Plain     *string                `json:"plain,omitempty"`
	Pretty    *string                `json:"pretty,omitempty"`
	HasVars   bool                   `json:"has_vars,omitempty"`
	Multiple  bool                   `json:"multiple,omitempty"`
	Predicate *DomainReplayPredicate `json:"predicate,omitempty"`
}

// DomainReplayPredicate rebinds a detached historical presentation, not the
// executable object with a matching catalog name.
type DomainReplayPredicate struct {
	Relation   DomainReplayReference `json:"relation"`
	Event      string                `json:"event,omitempty"`
	Expression string                `json:"expression"`
}

func CaptureDomainReplayRelation(read catalog.Read, owner ids.ObjectAddress) (DomainReplayReference, error) {
	if owner.ClassID != ids.RelationClassID {
		return DomainReplayReference{}, badDomainReplayTree()
	}
	return captureDomainReplayReference(read, authorization.Read{}, owner, nil)
}

type DomainReplayTreeConstant struct {
	Type      uint32                 `json:"type"`
	Typmod    *int32                 `json:"typmod"`
	Collation uint32                 `json:"collation,omitempty"`
	Datum     *DomainReplayTreeDatum `json:"datum"`
}

func badDomainReplayTree() error {
	return fmt.Errorf("stuntgres: invalid native node tree replay value")
}

func (t *DomainReplayTree) matches(root *sqltype.NodeTreePayload) bool {
	if root == nil {
		return false
	}
	kind := root.RecipeKind()
	switch t.Owner {
	case ReplayTreeScalar:
		_, _, constant := root.ConstDatum()
		return kind == sqltype.NodeTreeRecipeScalar && constant == (t.Presentation == nil)
	case ReplayTreePolicy, ReplayTreeTrigger, ReplayTreeTypeDefault:
		return kind == sqltype.NodeTreeRecipeScalar
	case ReplayTreeList:
		return kind == sqltype.NodeTreeRecipeList || kind == sqltype.NodeTreeRecipeAbsent
	case ReplayTreeRewriteQual:
		return t.Presentation == nil && kind == sqltype.NodeTreeRecipeAbsent ||
			t.Presentation != nil && kind == sqltype.NodeTreeRecipeScalar
	case ReplayTreePartition:
		return kind == sqltype.NodeTreeRecipePartition
	case ReplayTreeActions:
		return kind == sqltype.NodeTreeRecipeQueryList
	case ReplayTreeDeclaration, ReplayTreeProgram:
		return kind == sqltype.NodeTreeRecipeQuery || kind == sqltype.NodeTreeRecipeQueryList
	}
	return false
}

func replayTreeText(s string) bool { return utf8.ValidString(s) && strings.IndexByte(s, 0) < 0 }

func (t *DomainReplayTree) validShape() bool {
	if t == nil || t.Recipe == nil || t.NativeKey == nil || *t.NativeKey == "" || !replayTreeText(*t.NativeKey) {
		return false
	}
	p := t.Presentation
	if p != nil {
		if predicate := p.Predicate; predicate != nil {
			if p.Plain != nil || p.Pretty != nil || p.HasVars || p.Multiple || predicate.Relation.Class != ids.RelationClassID ||
				predicate.Relation.Schema == "" || predicate.Relation.Name == "" || predicate.Expression == "" || !replayTreeText(predicate.Expression) {
				return false
			}
			switch t.Owner {
			case ReplayTreePolicy:
				if predicate.Event != "" {
					return false
				}
			case ReplayTreeRewriteQual:
				switch predicate.Event {
				case "UPDATE", "INSERT", "DELETE":
				default:
					return false
				}
			default:
				return false
			}
		} else if p.Plain == nil || p.Pretty == nil || !validReplayDisplay(*p.Plain, p.HasVars) || !validReplayDisplay(*p.Pretty, p.HasVars) ||
			p.Multiple && (!p.HasVars || *p.Plain != "" || *p.Pretty != "") {
			return false
		}
	}
	switch t.Owner {
	case ReplayTreeScalar:
		if p != nil && p.Multiple {
			return false
		}
	case ReplayTreeList:
		if p == nil || p.HasVars || p.Multiple {
			return false
		}
	case ReplayTreePolicy:
		if p == nil || p.Predicate == nil {
			return false
		}
	case ReplayTreeTrigger:
		if p == nil {
			return false
		}
	case ReplayTreeRewriteQual:
		if p != nil && p.Predicate == nil {
			return false
		}
	case ReplayTreeActions, ReplayTreeDeclaration, ReplayTreeProgram, ReplayTreePartition, ReplayTreeTypeDefault:
		if p != nil {
			return false
		}
	default:
		return false
	}
	for _, c := range t.Constants {
		if c.Type == 0 || c.Typmod == nil || !c.Datum.validShape() {
			return false
		}
	}
	return true
}

// CaptureDomainReplayTreeRecipe borrows the actual producer payload.
func CaptureDomainReplayTreeRecipe(ctx context.Context, read catalog.Read, roles authorization.Read, root *sqltype.NodeTreePayload, owner, key string, presentation *DomainReplayPresentation, scalar func(context.Context, sqltype.Usage, sqltype.Value) (DomainReplayNode, error)) (*DomainReplayTree, error) {
	tree := &DomainReplayTree{Owner: owner, NativeKey: &key, Presentation: presentation}
	if !tree.matches(root) {
		return nil, badDomainReplayTree()
	}
	indexes := make(map[ids.ObjectAddress]uint32)
	ref := func(_ context.Context, address ids.ObjectAddress) (uint32, error) {
		if index := indexes[address]; index != 0 {
			return index, nil
		}
		record, err := captureDomainReplayReference(read, roles, address, nil)
		if err != nil {
			return 0, err
		}
		tree.References = append(tree.References, record)
		index := uint32(len(tree.References))
		indexes[address] = index
		return index, nil
	}
	identity := func(ctx context.Context, kind sqltype.NodeTreeIdentityKind, id uint32) (uint32, error) {
		return ref(ctx, ids.ObjectAddress{ClassID: replayTreeIdentityClass(kind), ObjectID: ids.OID(id)})
	}
	typ := func(ctx context.Context, d *sqltype.Descriptor) (uint32, error) {
		if d == nil {
			return 0, badDomainReplayTree()
		}
		actual, ok := read.LookupType(d.ID())
		if !ok || d != actual {
			return 0, replayReferenceError(ids.TypeClassID, d.Name())
		}
		return identity(ctx, sqltype.NodeTreeIdentityType, uint32(d.ID()))
	}
	constant := func(ctx context.Context, root *sqltype.NodeTreePayload, usage sqltype.Usage, value sqltype.Value) (uint32, error) {
		typeToken, err := typ(ctx, usage.Type)
		if err != nil {
			return 0, err
		}
		var collation uint32
		if usage.Collation.ID != 0 {
			collation, err = identity(ctx, sqltype.NodeTreeIdentityCollation, usage.Collation.ID)
			if err != nil {
				return 0, err
			}
		}
		capture := treeDatumCapture{root: root, ref: ref, scalar: scalar, leaf: -1}
		datum, err := capture.datum(ctx, usage, value)
		if err != nil {
			return 0, err
		}
		typmod := usage.Typmod
		tree.Constants = append(tree.Constants, DomainReplayTreeConstant{Type: typeToken, Typmod: &typmod, Collation: collation, Datum: &datum})
		return uint32(len(tree.Constants)), nil
	}
	recipe, err := sqltype.ExportNodeTreeRecipe(ctx, root, sqltype.NodeTreeRecipeEncoder{Identity: identity, Type: typ, Const: constant})
	if err != nil {
		return nil, err
	}
	tree.Recipe = recipe
	if !tree.validShape() {
		return nil, badDomainReplayTree()
	}
	return tree, nil
}

// WalkDomainReplayTreeReferences collects the same selected identities without
// constructing records, serializing keys, or regenerating any Const images.
func WalkDomainReplayTreeReferences(ctx context.Context, read catalog.Read, roles authorization.Read, root *sqltype.NodeTreePayload, visit func(ids.ObjectAddress) error, datum func(*sqltype.NodeTreePayload, sqltype.Usage, sqltype.Value) error) error {
	recorded := make(map[ids.ObjectAddress]bool)
	identity := func(_ context.Context, kind sqltype.NodeTreeIdentityKind, id uint32) (uint32, error) {
		address := ids.ObjectAddress{ClassID: replayTreeIdentityClass(kind), ObjectID: ids.OID(id)}
		if recorded[address] {
			return id, nil
		}
		if _, err := captureDomainReplayReference(read, roles, address, visit); err != nil {
			return 0, err
		}
		recorded[address] = true
		return id, nil
	}
	typ := func(ctx context.Context, d *sqltype.Descriptor) (*sqltype.Descriptor, error) {
		if _, err := identity(ctx, sqltype.NodeTreeIdentityType, uint32(d.ID())); err != nil {
			return nil, err
		}
		return d, nil
	}
	_, err := (sqltype.NodeTreeRemapper{Identity: identity, Type: typ, Const: func(ctx context.Context, root *sqltype.NodeTreePayload, u sqltype.Usage, v sqltype.Value) (*sqltype.NodeTreePayload, error) {
		if _, err := typ(ctx, u.Type); err != nil {
			return nil, err
		}
		if u.Collation.ID != 0 {
			if _, err := identity(ctx, sqltype.NodeTreeIdentityCollation, u.Collation.ID); err != nil {
				return nil, err
			}
		}
		return root, datum(root, u, v)
	}}).Remap(ctx, root)
	return err
}

type domainTreeReplay struct {
	env          *DomainReplayEnv
	captured     *DomainReplayTree
	addresses    []ids.ObjectAddress
	constantSeen []bool
	leaf         int   // Alias leaf number within the Const being restored.
	unowned      []int // Alias leaves of that Const that are plain numbers.
}

func (r *domainTreeReplay) reference(ctx context.Context, index uint32, class ids.OID) (ids.ObjectAddress, error) {
	if err := ctx.Err(); err != nil {
		return ids.ObjectAddress{}, err
	}
	if index == 0 || uint64(index) > uint64(len(r.addresses)) {
		return ids.ObjectAddress{}, badDomainReplayTree()
	}
	a := r.addresses[index-1]
	if a != (ids.ObjectAddress{}) {
		if a.ClassID != class {
			return ids.ObjectAddress{}, badDomainReplayTree()
		}
		return a, nil
	}
	a, err := r.captured.References[index-1].resolve(r.env.Catalog, r.env.Roles, class)
	if err != nil {
		return ids.ObjectAddress{}, err
	}
	r.addresses[index-1] = a
	return a, nil
}

func (r *domainTreeReplay) identity(ctx context.Context, kind sqltype.NodeTreeIdentityKind, index uint32) (uint32, error) {
	a, err := r.reference(ctx, index, replayTreeIdentityClass(kind))
	return uint32(a.ObjectID), err
}

func (r *domainTreeReplay) typ(ctx context.Context, index uint32) (*sqltype.Descriptor, error) {
	a, err := r.reference(ctx, index, ids.TypeClassID)
	if err != nil {
		return nil, err
	}
	d, ok := r.env.Catalog.Type(a)
	if !ok || d.SQLType == nil {
		return nil, badDomainReplayTree()
	}
	return d.SQLType, nil
}

func (r *domainTreeReplay) constant(ctx context.Context, index uint32) (*sqltype.NodeTreePayload, error) {
	if index == 0 || uint64(index) > uint64(len(r.constantSeen)) || r.constantSeen[index-1] {
		return nil, badDomainReplayTree()
	}
	r.constantSeen[index-1] = true
	c := r.captured.Constants[index-1]
	typ, err := r.typ(ctx, c.Type)
	if err != nil {
		return nil, err
	}
	usage := typ.Usage()
	usage.Typmod = *c.Typmod
	if c.Collation == 0 {
		usage.Collation = sqltype.CollationRef{}
	} else {
		a, err := r.reference(ctx, c.Collation, ids.CollationClassID)
		if err != nil {
			return nil, err
		}
		d, ok := r.env.Catalog.Collation(a)
		if !ok {
			return nil, badDomainReplayTree()
		}
		if err := (catalog.CollationProvider{}).Validate(r.env.Catalog, d); err != nil {
			return nil, err
		}
		usage.Collation, err = d.Usage()
		if err != nil {
			return nil, err
		}
	}
	if typ.ID() == sqltype.Unknown {
		if usage != typ.Usage() || !c.Datum.isUnknown() {
			return nil, badDomainReplayTree()
		}
		if c.Datum.Null != nil {
			return sqltype.NewNodeTreeUnknownConst(ctx, typ, "", true)
		}
		return sqltype.NewNodeTreeUnknownConst(ctx, typ, *c.Datum.Unknown, false)
	}
	if !usage.Valid() {
		return nil, badDomainReplayTree()
	}
	r.leaf, r.unowned = -1, nil
	value, err := r.datum(ctx, usage, c.Datum)
	if err != nil {
		return nil, err
	}
	root, err := sqltype.NewNodeTreeConst(ctx, usage, value)
	if err != nil {
		return nil, err
	}
	return root.WithUnownedAliases(r.unowned...)
}

func restoreDomainReplayTree(env *DomainReplayEnv, usage sqltype.Usage, record *DomainReplayTree) (sqltype.Value, DomainReplayProvenance, error) {
	if env.Catalog.CatalogOwner() == nil || env.Catalog.State() == nil || !record.validShape() {
		return sqltype.Value{}, 0, badDomainReplayTree()
	}
	actual, ok := env.Catalog.LookupType(sqltype.PgNodeTree)
	if !ok || usage.Type != actual {
		return sqltype.Value{}, 0, badDomainReplayTree()
	}
	r := domainTreeReplay{env: env, captured: record, addresses: make([]ids.ObjectAddress, len(record.References)), constantSeen: make([]bool, len(record.Constants))}
	root, err := sqltype.ImportNodeTreeRecipe(env.Context, record.Recipe, sqltype.NodeTreeRecipeDecoder{Identity: r.identity, Type: r.typ, Const: r.constant})
	if err != nil {
		return sqltype.Value{}, 0, err
	}
	if !record.matches(root) {
		return sqltype.Value{}, 0, badDomainReplayTree()
	}
	seen := make(map[ids.ObjectAddress]bool, len(r.addresses))
	for _, a := range r.addresses {
		if a == (ids.ObjectAddress{}) || seen[a] {
			return sqltype.Value{}, 0, badDomainReplayTree()
		}
		seen[a] = true
	}
	for _, seen := range r.constantSeen {
		if !seen {
			return sqltype.Value{}, 0, badDomainReplayTree()
		}
	}
	if err := env.Context.Err(); err != nil {
		return sqltype.Value{}, 0, err
	}
	carrier := replayedDomainTree{root: root, owner: record.Owner, key: *record.NativeKey}
	if p := record.Presentation; p != nil {
		if p.Predicate != nil {
			carrier.presentation.Contextual, err = restoreTreePredicate(env, record.Owner, p.Predicate, root)
			if err != nil {
				return sqltype.Value{}, 0, err
			}
		} else {
			carrier.presentation = DomainReplayDisplay{Plain: *p.Plain, Pretty: *p.Pretty, HasVars: p.HasVars, Multiple: p.Multiple, Present: true}
		}
	}
	value, err := sqltype.Tree(actual, carrier)
	if err != nil {
		return sqltype.Value{}, 0, err
	}
	return value, DomainReplayExactTree, nil
}

type DomainReplayDisplay struct {
	Plain, Pretty              string
	HasVars, Multiple, Present bool
	Contextual                 sqltype.StructuralTree
}

func validReplayDisplay(text string, hasVars bool) bool {
	if !utf8.ValidString(text) || !hasVars && strings.IndexByte(text, 0) >= 0 {
		return false
	}
	_, err := replayDisplayAttributes(nil, text, nil)
	return err == nil
}

// Render resolves only attribute presentation slots, never stored SQL. The
// same typed renderer that handles fresh trees renders the destination names.
func (d DomainReplayDisplay) Render(ctx context.Context, pretty bool, attribute func(int32) (string, error)) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	text := d.Plain
	if pretty {
		text = d.Pretty
	}
	return replayDisplayAttributes(ctx, text, attribute)
}

func replayDisplayAttributes(ctx context.Context, text string, attribute func(int32) (string, error)) (string, error) {
	prefix, rest, found := strings.Cut(text, "\x00")
	if !found {
		return text, nil
	}
	var output strings.Builder
	for {
		token, next, ok := strings.Cut(rest, "\x00")
		if !ok || token == "" || token[0] == '+' {
			return "", badDomainReplayTree()
		}
		n, err := strconv.ParseInt(token, 10, 32)
		if err != nil || n == 0 {
			return "", badDomainReplayTree()
		}
		if attribute != nil {
			if err := ctx.Err(); err != nil {
				return "", err
			}
			name, err := attribute(int32(n))
			if err != nil {
				return "", err
			}
			output.WriteString(prefix)
			output.WriteString(name)
		}
		prefix, rest, found = strings.Cut(next, "\x00")
		if !found {
			if attribute != nil {
				output.WriteString(prefix)
			}
			return output.String(), nil
		}
	}
}

type replayedDomainTree struct {
	root         *sqltype.NodeTreePayload
	owner, key   string
	presentation DomainReplayDisplay
}

func (t replayedDomainTree) PostgresNodeTree() *sqltype.NodeTreePayload { return t.root }
func (t replayedDomainTree) StructuralOutput(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return t.key, nil
}

// ReplayedDomainTreePresentation borrows only destination-owned carrier facts.
// It never admits an unrelated StructuralTree as replay authority.
func ReplayedDomainTreePresentation(carrier sqltype.StructuralTree) (string, DomainReplayDisplay, bool) {
	t, ok := carrier.(replayedDomainTree)
	return t.owner, t.presentation, ok
}
