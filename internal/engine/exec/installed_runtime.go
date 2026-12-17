package exec

import "stuntgres/internal/engine/plan"

// installedRuntime is the evaluation context as installed extension nodes see
// it: the family interfaces returned by plan.InstalledRuntime, with the Eval,
// Open and Advance methods and the helpers only they use. It holds only the
// context pointer, so returning it as any of the interfaces does not allocate.
type installedRuntime struct{ c *Context }

var _ plan.InstalledRuntime = installedRuntime{}

// Installed returns the context's runtime for installed extension nodes.
func (c *Context) Installed() plan.InstalledRuntime { return installedRuntime{c} }

func (r installedRuntime) Scalar() plan.InstalledScalarRuntime { return r }

func (r installedRuntime) Dblink() plan.InstalledDblinkRuntime { return r }

func (r installedRuntime) Pageinspect() plan.InstalledPageinspectRuntime { return r }

func (r installedRuntime) PgBuffercache() plan.InstalledPgBuffercacheRuntime { return r }

func (r installedRuntime) PgFreespace() plan.InstalledPgFreespaceRuntime { return r }

func (r installedRuntime) PgStatStatements() plan.InstalledPgStatStatementsRuntime { return r }

func (r installedRuntime) Pgvisibility() plan.InstalledPgvisibilityRuntime { return r }

func (r installedRuntime) PostgresFDW() plan.InstalledPostgresFDWRuntime { return r }
