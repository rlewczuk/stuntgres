package extension

import (
	"fmt"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

type PageinspectProvider struct{ control catalog.ExtensionControl }

func (*PageinspectProvider) ownsFixedOutputs(*catalog.Procedure) bool { return true }

var StockPageinspect = &PageinspectProvider{control: catalog.ExtensionControl{Version: "1.13", Superuser: true, Relocatable: true, Comment: new("inspect the contents of database pages at a low level")}}

func (p *PageinspectProvider) Control() catalog.ExtensionControl { return p.control.Detached() }
func (*PageinspectProvider) Versions() catalog.ExtensionVersions {
	return catalog.ExtensionVersions{Bases: []string{"1.13"}}
}
func PageinspectProviderOf(p *catalog.Procedure) *PageinspectProvider {
	if p == nil {
		return nil
	}
	provider, _ := p.Implementation.(*PageinspectProvider)
	return provider
}

type pageinspectMember struct {
	Name, Source string
	Signature    catalog.ProcedureSignature
	Result       ids.OID
	Declaration  catalog.InstalledRoutineDeclaration
}

var PageinspectMembers = [...]pageinspectMember{
	{"brin_page_type", "brin_page_type", "17", 25, catalog.InstalledRoutineDeclaration{Parallel: 's', ArgumentNames: [4]string{"page"}}},
	{"brin_metapage_info", "brin_metapage_info", "17", 2249, catalog.InstalledRoutineDeclaration{Parallel: 's', Outputs: catalog.NewRoutineOutputs([]ids.OID{25, 23, 23, 20}, "page", "magic", "version", "pagesperrange", "lastrevmappage")}},
	{"brin_revmap_data", "brin_revmap_data", "17", 27, catalog.InstalledRoutineDeclaration{Parallel: 's', ReturnsSet: true, Rows: 1000, Outputs: catalog.NewRoutineOutputs([]ids.OID{27}, "page", "pages")}},
	{"brin_page_items", "brin_page_items", "17,2205", 2249, catalog.InstalledRoutineDeclaration{Parallel: 'r', ReturnsSet: true, Rows: 1000, Outputs: catalog.NewRoutineOutputs([]ids.OID{23, 20, 23, 16, 16, 16, 16, 25}, "page", "index_oid", "itemoffset", "blknum", "attnum", "allnulls", "hasnulls", "placeholder", "empty", "value")}},
	{"bt_page_items", "bt_page_items_bytea", "17", 2249, catalog.InstalledRoutineDeclaration{Parallel: 's', ReturnsSet: true, Rows: 1000, Outputs: catalog.NewRoutineOutputs([]ids.OID{21, 27, 21, 16, 16, 25, 16, 27, 1010}, "page", "itemoffset", "ctid", "itemlen", "nulls", "vars", "data", "dead", "htid", "tids")}},
	{"fsm_page_contents", "fsm_page_contents", "17", 25, catalog.InstalledRoutineDeclaration{Parallel: 's', ArgumentNames: [4]string{"page"}}},
	{"gin_metapage_info", "gin_metapage_info", "17", 2249, catalog.InstalledRoutineDeclaration{Parallel: 's', Outputs: catalog.NewRoutineOutputs([]ids.OID{20, 20, 23, 20, 20, 20, 20, 20, 20, 23}, "page", "pending_head", "pending_tail", "tail_free_size", "n_pending_pages", "n_pending_tuples", "n_total_pages", "n_entry_pages", "n_data_pages", "n_entries", "version")}},
	{"gin_page_opaque_info", "gin_page_opaque_info", "17", 2249, catalog.InstalledRoutineDeclaration{Parallel: 's', Outputs: catalog.NewRoutineOutputs([]ids.OID{20, 23, 1009}, "page", "rightlink", "maxoff", "flags")}},
	{"gin_leafpage_items", "gin_leafpage_items", "17", 2249, catalog.InstalledRoutineDeclaration{Parallel: 's', ReturnsSet: true, Rows: 1000, Outputs: catalog.NewRoutineOutputs([]ids.OID{27, 21, 1010}, "page", "first_tid", "nbytes", "tids")}},
	{"page_header", "page_header", "17", 2249, catalog.InstalledRoutineDeclaration{Parallel: 's', Outputs: catalog.NewRoutineOutputs([]ids.OID{3220, 21, 21, 23, 23, 23, 23, 21, 28}, "page", "lsn", "checksum", "flags", "lower", "upper", "special", "pagesize", "version", "prune_xid")}},
	{"page_checksum", "page_checksum_1_9", "17,20", 21, catalog.InstalledRoutineDeclaration{Parallel: 's', ArgumentNames: [4]string{"page", "blkno"}}},
	{"hash_page_type", "hash_page_type", "17", 25, catalog.InstalledRoutineDeclaration{Parallel: 's', ArgumentNames: [4]string{"page"}}},
	{"hash_page_stats", "hash_page_stats", "17", 2249, catalog.InstalledRoutineDeclaration{Parallel: 's', Outputs: catalog.NewRoutineOutputs([]ids.OID{23, 23, 23, 23, 20, 20, 20, 23, 23}, "page", "live_items", "dead_items", "page_size", "free_size", "hasho_prevblkno", "hasho_nextblkno", "hasho_bucket", "hasho_flag", "hasho_page_id")}},
	{"hash_page_items", "hash_page_items", "17", 2249, catalog.InstalledRoutineDeclaration{Parallel: 's', ReturnsSet: true, Rows: 1000, Outputs: catalog.NewRoutineOutputs([]ids.OID{23, 27, 20}, "page", "itemoffset", "ctid", "data")}},
	{"hash_metapage_info", "hash_metapage_info", "17", 2249, catalog.InstalledRoutineDeclaration{Parallel: 's', Outputs: catalog.NewRoutineOutputs([]ids.OID{20, 20, 701, 23, 23, 23, 23, 20, 20, 20, 20, 20, 20, 26, 1016, 1016}, "page", "magic", "version", "ntuples", "ffactor", "bsize", "bmsize", "bmshift", "maxbucket", "highmask", "lowmask", "ovflpoint", "firstfree", "nmaps", "procid", "spares", "mapp")}},
	{"heap_page_items", "heap_page_items", "17", 2249, catalog.InstalledRoutineDeclaration{Parallel: 's', ReturnsSet: true, Rows: 1000, Outputs: catalog.NewRoutineOutputs([]ids.OID{21, 21, 21, 21, 28, 28, 23, 27, 23, 23, 21, 25, 26, 17}, "page", "lp", "lp_off", "lp_flags", "lp_len", "t_xmin", "t_xmax", "t_field3", "t_ctid", "t_infomask2", "t_infomask", "t_hoff", "t_bits", "t_oid", "t_data")}},
	{"heap_tuple_infomask_flags", "heap_tuple_infomask_flags", "23,23", 2249, catalog.InstalledRoutineDeclaration{Parallel: 's', Outputs: catalog.NewRoutineOutputs([]ids.OID{1009, 1009}, "t_infomask", "t_infomask2", "raw_flags", "combined_flags")}},
	{"tuple_data_split", "tuple_data_split", "26,17,23,23,25", 1001, catalog.InstalledRoutineDeclaration{Parallel: 'r'}},
	{"tuple_data_split", "tuple_data_split", "26,17,23,23,25,16", 1001, catalog.InstalledRoutineDeclaration{Parallel: 'r'}},
	{"heap_page_item_attrs", "", "17,2205,16", 2249, catalog.InstalledRoutineDeclaration{Parallel: 'r', ReturnsSet: true, Rows: 1000, Outputs: catalog.NewRoutineOutputs([]ids.OID{21, 21, 21, 21, 28, 28, 23, 27, 23, 23, 21, 25, 26, 1001}, "page", "rel_oid", "do_detoast", "lp", "lp_off", "lp_flags", "lp_len", "t_xmin", "t_xmax", "t_field3", "t_ctid", "t_infomask2", "t_infomask", "t_hoff", "t_bits", "t_oid", "t_attrs")}},
	{"heap_page_item_attrs", "", "17,2205", 2249, catalog.InstalledRoutineDeclaration{Parallel: 'r', ReturnsSet: true, Rows: 1000, Outputs: catalog.NewRoutineOutputs([]ids.OID{21, 21, 21, 21, 28, 28, 23, 27, 23, 23, 21, 25, 26, 1001}, "page", "rel_oid", "lp", "lp_off", "lp_flags", "lp_len", "t_xmin", "t_xmax", "t_field3", "t_ctid", "t_infomask2", "t_infomask", "t_hoff", "t_bits", "t_oid", "t_attrs")}},
	{"gist_page_opaque_info", "gist_page_opaque_info", "17", 2249, catalog.InstalledRoutineDeclaration{Parallel: 's', Outputs: catalog.NewRoutineOutputs([]ids.OID{3220, 3220, 20, 1009}, "page", "lsn", "nsn", "rightlink", "flags")}},
	{"gist_page_items_bytea", "gist_page_items_bytea", "17", 2249, catalog.InstalledRoutineDeclaration{Parallel: 's', ReturnsSet: true, Rows: 1000, Outputs: catalog.NewRoutineOutputs([]ids.OID{21, 27, 21, 16, 17}, "page", "itemoffset", "ctid", "itemlen", "dead", "key_data")}},
	{"gist_page_items", "gist_page_items", "17,2205", 2249, catalog.InstalledRoutineDeclaration{Parallel: 'r', ReturnsSet: true, Rows: 1000, Outputs: catalog.NewRoutineOutputs([]ids.OID{21, 27, 21, 16, 25}, "page", "index_oid", "itemoffset", "ctid", "itemlen", "dead", "keys")}},
}

const pageinspectAttrsFirstSlot = 19

func pageinspectStrict(slot int) bool {
	return slot < 17 || slot >= pageinspectAttrsFirstSlot+len(pageinspectAttrsBodies)
}

func (p *PageinspectProvider) validateRecipe(v catalog.Read, ext *catalog.Extension) error {
	if p != StockPageinspect ||
		v.CatalogOwner() == nil ||
		!currentManifest(v, ext) ||
		ext.Name() != "pageinspect" ||
		ext.Version != "1.13" ||
		len(ext.Members) != len(PageinspectMembers) {
		return fmt.Errorf("stuntgres: invalid pageinspect manifest")
	}
	for _, address := range ext.Members {
		proc, ok := v.Procedure(address)
		if !ok {
			return fmt.Errorf("stuntgres: missing pageinspect member")
		}
		if _, err := ProcedureSymbol(v, proc); err != nil {
			return err
		}
	}
	return nil
}
func (p *PageinspectProvider) ValidateExtension(v catalog.Read, ext *catalog.Extension) error {
	return ValidateCurrentInstallation(v, ext, p)
}
func (p *PageinspectProvider) ValidateProcedure(v catalog.Read, proc *catalog.Procedure) error {
	return ValidateProcedureOrigin(v, proc, p)
}
func ValidatePageinspectIdentity(v catalog.Read, proc *catalog.Procedure, ref ids.ObjectRef) error {
	actual, ok := v.Procedure(ref.Address)
	if v.CatalogOwner() == nil ||
		!ok ||
		proc == nil ||
		actual != proc ||
		ref.Domain() != v.CatalogOwner().Domain ||
		ref.Epoch != v.Epoch() ||
		PageinspectProviderOf(proc) != StockPageinspect {
		return fmt.Errorf("stuntgres: invalid stored pageinspect identity")
	}
	return StockPageinspect.ValidateProcedure(v, proc)
}
func (p *PageinspectProvider) Stage(stage Stage, ext *catalog.Extension, owner authorization.PrincipalRef) error {
	ext.Members = make([]ids.ObjectAddress, len(PageinspectMembers))
	for i, m := range PageinspectMembers {
		oid, err := stage.AllocateOID()
		if err != nil {
			return err
		}
		revision, err := stage.Revision()
		if err != nil {
			return err
		}
		address := ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: oid}
		proc := &catalog.Procedure{
			ObjectAddress:   address,
			ObjectNamespace: ext.TargetNamespace,
			Extension:       ext.Address(),
			ObjectRevision:  revision,
			ObjectName:      m.Name,
			Signature:       m.Signature,
			RoutineKind:     catalog.FunctionRoutine,
			Owner:           owner,
			Result:          m.Result,
			Volatility:      expr.Volatile,
			Strict:          pageinspectStrict(i),
			InputNames:      pageinspectSplitNames(i),
			Installed:       m.Declaration,
			Display:         catalog.RoutineDisplay{Language: catalog.CRoutineLanguage, Source: m.Source},
			Implementation:  p,
		}
		proc.Display.Binary, proc.Display.HasBinary = "$libdir/pageinspect", true
		if m.Source == "" {
			proc.Display = catalog.RoutineDisplay{Language: catalog.SQLRoutineLanguage}
			proc.DeclarationBody, err = capturePageinspectDeclaration(stage.Context(), stage.CurrentRead(), ext.Members, i)
			if err != nil {
				return err
			}
		}
		if stage.LookupName(catalog.DescriptorNameKey(proc)) != (ids.ObjectAddress{}) {
			return sqlstate.New("42723", fmt.Sprintf("function %q already exists with same argument types", proc.Name()))
		}
		if err := stage.Create(proc); err != nil {
			return err
		}
		ext.Members[i] = address
	}
	return nil
}

func ValidatePageinspectCall(v catalog.Read, p *catalog.Procedure, call functions.Pageinspect) error {
	if p == nil || PageinspectProviderOf(p) != StockPageinspect || call.RoutineReference != p {
		return fmt.Errorf("stuntgres: invalid pageinspect call identity")
	}
	symbol, err := ProcedureSymbol(v, p)
	if err != nil {
		return err
	}
	if symbol != call.Member {
		return fmt.Errorf("stuntgres: invalid pageinspect call member")
	}
	if err := call.ValidateArguments(call.Args); err != nil {
		return err
	}
	arity := 1
	for _, ch := range p.Signature {
		if ch == ',' {
			arity++
		}
	}
	if len(call.Args) != arity {
		return fmt.Errorf("stuntgres: invalid pageinspect overload arity")
	}
	usage := call.ResultUsage()
	outputs := p.OutputDeclaration()
	if p.Result != 2249 {
		d, ok := v.LookupType(sqltype.ID(p.Result))
		if !ok || usage != d.Usage() {
			return fmt.Errorf("stuntgres: invalid pageinspect scalar result")
		}
	} else {
		if usage.Type == nil || outputs == nil || usage.Type.CompositeLen() != outputs.Len() {
			return fmt.Errorf("stuntgres: invalid pageinspect record result")
		}
		for i := range outputs.Len() {
			m := usage.Type.CompositeMember(i)
			d, ok := v.LookupType(sqltype.ID(outputs.Type(i)))
			if !ok || m.Attribute != int32(i+1) || m.Name != outputs.Name(outputs.Inputs()+i) || m.Usage != d.Usage() {
				return fmt.Errorf("stuntgres: invalid pageinspect OUT field")
			}
		}
	}
	return nil
}

func (*PageinspectProvider) identifyProcedure(in identityInput) (procedureIdentity, bool) {
	id := procedureIdentity{kind: catalog.FunctionRoutine, volatility: expr.Immutable, strict: true}
	id.count = len(PageinspectMembers)
	if in.slot >= id.count {
		return id, false
	}
	m := PageinspectMembers[in.slot]
	id.name, id.signature, id.result, id.volatility = m.Name, m.Signature, m.Result, expr.Volatile
	id.strict = pageinspectStrict(in.slot)
	display := catalog.RoutineDisplay{Language: catalog.CRoutineLanguage, Source: m.Source, Binary: "$libdir/pageinspect", HasBinary: true}
	var body sqltype.StructuralTree
	if m.Source == "" {
		display = catalog.RoutineDisplay{Language: catalog.SQLRoutineLanguage}
		body = pageinspectAttrsBodies[in.slot-pageinspectAttrsFirstSlot]
	}
	if in.p.Installed != m.Declaration ||
		in.p.Display != display ||
		!sameDeclarationBody(in.p.DeclarationBody, body) ||
		in.p.Language != (ids.ObjectAddress{}) ||
		in.p.SQLBody != nil ||
		in.p.SQLDefaults != nil ||
		in.p.LiteralDefaults != nil ||
		in.p.InputNames != pageinspectSplitNames(in.slot) ||
		len(in.p.Body) != 0 {
		return id, false
	}
	return id, true
}
