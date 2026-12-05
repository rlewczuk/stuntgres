package exec

import "stuntgres/internal/engine/plan"

// installedRuntime is the evaluation context as installed extension nodes see
// it: the Eval, Open and Advance methods of plan.InstalledRuntime and the
// helpers only they use. It holds only the context pointer, so returning it as
// the interface does not allocate.
type installedRuntime struct{ c *Context }

var _ plan.InstalledRuntime = installedRuntime{}

// Installed returns the context's runtime for installed extension nodes.
func (c *Context) Installed() plan.InstalledRuntime { return installedRuntime{c} }
