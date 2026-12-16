package control

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/dump"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/stored"
)

func collectStatisticsDump(ctx context.Context, c *dumpCollection, _ ids.ObjectAddress, raw catalog.Descriptor) error {
	d := raw.(*catalog.Statistics)
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := (catalog.StatisticsProvider{}).Validate(c.catalog, d); err != nil {
		return err
	}
	event := dump.Event{OID: d.Address().ObjectID}
	predecessors := []dump.Event{{OID: d.Relation.Address.ObjectID}}
	var dependencyError error
	d.VisitDependencies(func(a ids.ObjectAddress, _ byte) {
		if dependencyError != nil || a.ClassID == ids.NamespaceClassID {
			return
		}
		predecessor, err := (Resolver{}).Predecessor(c.catalog, a, d.Address())
		if err != nil {
			dependencyError = err
			return
		}
		source := dump.Event{OID: predecessor}
		if predecessor != 0 && !slices.Contains(predecessors, source) {
			predecessors = append(predecessors, source)
		}
	})
	if dependencyError != nil {
		return dependencyError
	}
	c.statistics = append(c.statistics, d)
	c.graph[event] = predecessors
	return nil
}
func statisticsDumpStatement(view catalog.Read, roles authorization.Read, d *catalog.Statistics) (dump.Statement, error) {
	if err := (catalog.StatisticsProvider{}).Validate(view, d); err != nil {
		return dump.Statement{}, err
	}
	owner, err := roles.Descriptor(d.Owner)
	if err != nil {
		return dump.Statement{}, err
	}
	qualified := func(d catalog.Descriptor) string {
		return catalog.QuoteIdentifier(view.MustNamespace(d.Namespace()).Name()) + "." + catalog.QuoteIdentifier(d.Name())
	}
	rel := view.MustRelation(d.Relation.Address)
	var out strings.Builder
	out.WriteString("CREATE STATISTICS " + qualified(d))
	kinds := strings.ReplaceAll(d.Selection.Kinds(), "e", "")
	if kinds != "" {
		out.WriteString(" (")
	}
	for i, k := range kinds {
		if i > 0 {
			out.WriteString(", ")
		}
		switch k {
		case 'd':
			out.WriteString("ndistinct")
		case 'f':
			out.WriteString("dependencies")
		case 'm':
			out.WriteString("mcv")
		}
	}
	if kinds != "" {
		out.WriteString(")")
	}
	out.WriteString(" ON ")
	for i := range d.Selection.Len() {
		if i > 0 {
			out.WriteString(", ")
		}
		out.WriteString(catalog.QuoteIdentifier(rel.Columns[rel.IndexForAttribute(d.Selection.Key(i))].Name))
	}
	for i := range d.Expressions.Len() {
		if i > 0 || d.Selection.Len() > 0 {
			out.WriteString(", ")
		}
		text, err := (stored.Deparser{Catalog: view, Relation: rel}).SQL(context.Background(), d.Expressions.At(i).Definition(), stored.DeparseParent{})
		if err != nil {
			return dump.Statement{}, err
		}
		out.WriteString("(" + text + ")")
	}
	out.WriteString(" FROM " + qualified(rel) + ";\n")
	statement := dump.Statement{Owner: owner.Name, SQL: out.String()}
	if d.Owner.ID() != authorization.BootstrapPrincipalID {
		statement.PrivilegedCreation = true
		statement.FollowingSQL = "ALTER STATISTICS " + qualified(d) + " OWNER TO " + catalog.QuoteIdentifier(owner.Name) + ";\n"
	}
	if d.TargetSet {
		targetSQL := "ALTER STATISTICS " + qualified(d) + " SET STATISTICS " + strconv.Itoa(int(d.Target)) + ";\n"
		if !statement.PrivilegedCreation {
			statement.SQL += targetSQL
		}
	}
	return statement, nil
}

// Statistics follow the complete ordinary graph, including unrelated row and
// attribute-history events. Otherwise reminting OIDs during Restore can move a
// statistics declaration across a ready row event and change the next dump.
// Only statistics receive new edges; legacy object ordering is unchanged.
func (s *dumpScript) finishStatisticsGraph() {
	if len(s.statistics) == 0 {
		return
	}
	slices.SortFunc(s.statistics, func(a, b *catalog.Statistics) int {
		if order := strings.Compare(s.catalog.MustNamespace(a.Namespace()).Name(), s.catalog.MustNamespace(b.Namespace()).Name()); order != 0 {
			return order
		}
		return strings.Compare(a.Name(), b.Name())
	})
	first := dump.Event{OID: s.statistics[0].Address().ObjectID}
	predecessors := make([]dump.Event, 0, len(s.graph)-len(s.statistics))
	for predecessor := range s.graph {
		if _, statistics := s.catalog.Statistics(ids.ObjectAddress{ClassID: ids.StatisticExtClassID, ObjectID: predecessor.OID}); !statistics {
			predecessors = append(predecessors, predecessor)
		}
	}
	s.graph[first] = predecessors
	for i := 1; i < len(s.statistics); i++ {
		s.graph.Add(dump.Event{OID: s.statistics[i].Address().ObjectID}, dump.Event{OID: s.statistics[i-1].Address().ObjectID})
	}
}
