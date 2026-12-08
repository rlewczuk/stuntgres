package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceNodeTreeExactRepresentationPublications(t *testing.T) {
	publicationScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		nodeTreeExec(t, p, b, "CREATE TABLE nte_publication(v integer)", "CREATE TABLE nte_unfiltered(v integer)", "CREATE PUBLICATION publication_rt_nte FOR TABLE nte_publication WHERE(v>1),nte_unfiltered")
		predicate := fixture.NodeTreeIntOp(521, 16, fixture.NodeTreeVar(1, 1, 23, 0), fixture.NodeTreeIntOne)
		fixture.NodeTreeRoutes(t, p, b, "SELECT prqual FROM pg_publication_rel WHERE prrelid='nte_publication'::regclass", predicate, nil, "")
		fixture.NodeTreeRead(t, p, b, b.DB, "SELECT prqual FROM pg_publication_rel WHERE prrelid='nte_unfiltered'::regclass", nil)
		fixture.NodeTreeRoutes(t, p, b, "SELECT qual FROM pg_get_publication_tables('publication_rt_nte') WHERE relid='nte_publication'::regclass", predicate, nil, "")
		fixture.NodeTreeRead(t, p, b, b.DB, "SELECT qual FROM pg_get_publication_tables('publication_rt_nte') WHERE relid='nte_unfiltered'::regclass", nil)
	})
}
