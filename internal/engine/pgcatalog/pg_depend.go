package pgcatalog

import (
	"context"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// DependEdge is one pg_depend row before column encoding.
type DependEdge struct {
	Dependent, Referenced ids.ObjectAddress
	DepType               byte
}

type dependCollector struct {
	ctx     context.Context
	catalog catalog.Read
	runtime Runtime
	edges   []DependEdge
}

// CollectDepend gathers the dependency edges of a captured catalog.
//
// Repeated result/formal types share a declaration edge. Checked body and
// default expressions retain their independently captured dependency rows.
// Declaration scratch stays local so escaping visitors do not retain its map.
func CollectDepend(ctx context.Context, view catalog.Read, runtime Runtime) ([]DependEdge, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r := dependCollector{ctx: ctx, catalog: view, runtime: runtime}
	procedureReferences := make(map[ids.ObjectAddress]struct{})
	err, done := error(nil), false
	for _, descriptor := range view.Descriptors() {
		if err := r.ctx.Err(); err != nil {
			return nil, err
		}
		if membership := catalog.ExtensionMembership(descriptor); membership != (ids.ObjectAddress{}) {
			r.add(descriptor.Address(), membership, 'e')
		}
		switch d := descriptor.(type) {
		case *catalog.Transform:
			d.Dependencies(func(address ids.ObjectAddress) bool { r.add(d.Address(), address, 'n'); return true })
		case *catalog.Language:
			if d.Procedural {
				r.add(d.Address(), d.Call, 'n')
				r.add(d.Address(), d.Inline, 'n')
				r.add(d.Address(), d.Validator, 'n')
			}
		case *catalog.EventTrigger:
			r.add(d.Address(), d.Function.Address, 'n')
		case *catalog.AccessMethod:
			if !catalog.AccessMethodSeeded(d) {
				for _, dependency := range catalog.AccessMethodDependencies(d) {
					r.add(d.Address(), dependency.Address, dependency.Kind)
				}
			}
		case *catalog.Cast:
			for _, dependency := range catalog.CastDependencies(d) {
				r.add(d.Address(), dependency, catalog.CastDependencyKind(d))
			}
		case *catalog.OperatorClass:
			if !catalog.OperatorClassSeeded(d) {
				for _, dependency := range catalog.OperatorFamilyDependencies(r.catalog, d) {
					r.add(d.Address(), dependency.Address, dependency.Kind)
				}
			}
		case *catalog.OperatorFamily, *catalog.OperatorFamilyOperator, *catalog.OperatorFamilySupport:
			if !catalog.OperatorFamilySeeded(d) {
				for _, dependency := range catalog.OperatorFamilyDependencies(r.catalog, d) {
					r.add(d.Address(), dependency.Address, dependency.Kind)
				}
			}
		case *catalog.Operator:
			if !r.runtime.OperatorSeeded(d) {
				for _, address := range r.runtime.OperatorDependencies(r.catalog, d) {
					r.add(d.Address(), address, 'n')
				}
			}
		case *catalog.ForeignObject:
			for _, address := range ForeignDependencies(d) {
				if address != (ids.ObjectAddress{}) {
					r.add(d.Address(), address, 'n')
				}
			}
		case *catalog.Extension:
			r.add(d.Address(), d.TargetNamespace, 'n')
			prerequisites, err := catalog.ExtensionPrerequisites(r.catalog, d)
			if err != nil {
				return nil, err
			}
			for _, required := range prerequisites {
				r.add(d.Address(), required, 'n')
			}
		case *catalog.Procedure:
			_, err, done = r.procedure(d, procedureReferences)
		case *catalog.TSTemplate:
			r.add(d.Address(), d.Namespace(), 'n')
			r.add(d.Address(), d.Init, 'n')
			r.add(d.Address(), d.Lexize, 'n')
		case *catalog.TSParser:
			for _, dependency := range d.Dependencies() {
				r.add(d.Address(), dependency, 'n')
			}
		case *catalog.TSConfiguration:
			for _, dependency := range d.Dependencies() {
				r.add(d.Address(), dependency, 'n')
			}
		case *catalog.TSDictionary:
			r.add(d.Address(), d.Namespace(), 'n')
			r.add(d.Address(), d.Template, 'n')
		case *catalog.Collation:
			if !d.Seeded() {
				r.add(d.Address(), d.Namespace(), 'n')
			}
		case *catalog.Statistics:
			d.VisitDependencies(func(target ids.ObjectAddress, kind byte) { r.add(d.Address(), target, kind) })
		case *catalog.PublicationRelation:
			d.VisitDependencies(func(target ids.ObjectAddress, kind byte) { r.add(d.Address(), target, kind) })
		case *catalog.PublicationNamespace:
			d.VisitDependencies(func(target ids.ObjectAddress, kind byte) { r.add(d.Address(), target, kind) })
		case *catalog.Conversion:
			if !d.Seeded() {
				r.add(d.Address(), d.Namespace(), 'n')
				r.add(d.Address(), d.Handler, 'n')
			}
		case *catalog.Type:
			_, err, done = r.typ(d)
		case *catalog.Relation:
			_, err, done = r.relation(d)
		}
		if done {
			return nil, err
		}
	}
	for trigger := range catalog.ForeignKeyTriggerFacts(r.catalog) {
		if err := r.ctx.Err(); err != nil {
			return nil, err
		}
		r.add(ids.ObjectAddress{ClassID: 2620, ObjectID: trigger.OID}, ids.ObjectAddress{ClassID: 2606, ObjectID: trigger.Constraint.OID}, 'i')
	}
	if err := r.ctx.Err(); err != nil {
		return nil, err
	}
	return r.edges, nil
}

func capturePGDepend(in Input) ([][]sqltype.Value, error) {
	ctx, catalog, source := in.Context, in.Catalog, in.Source
	edges, err := CollectDepend(ctx, catalog, in.Runtime)
	if err != nil {
		return nil, err
	}
	const dependColumns = 7
	rows := make([][]sqltype.Value, len(edges))
	values := make([]sqltype.Value, len(edges)*dependColumns)
	for idx, edge := range edges {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		base := idx * dependColumns
		row := values[base : base+dependColumns : base+dependColumns]
		for i, n := range [6]int64{
			int64(edge.Dependent.ClassID),
			int64(edge.Dependent.ObjectID),
			int64(edge.Dependent.SubID),
			int64(edge.Referenced.ClassID),
			int64(edge.Referenced.ObjectID),
			int64(edge.Referenced.SubID),
		} {
			if i == 2 || i == 5 {
				row[i], err = sqltype.Integer(source.Columns[i].Usage.Type, n)
			} else {
				row[i], err = sqltype.OIDValue(source.Columns[i].Usage.Type, uint32(n))
			}
			if err != nil {
				return nil, err
			}
		}
		row[6] = sqltype.String(source.Columns[6].Usage.Type, asciiByteString(byte(edge.DepType)))
		rows[idx] = row
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sortRows(rows, 0, 1, 2, 3, 4, 5, 6)
	return rows, nil
}

func ForeignDependencies(d *catalog.ForeignObject) [4]ids.ObjectAddress {
	return [4]ids.ObjectAddress{d.Wrapper, d.Server, d.Handler, d.Validator}
}
