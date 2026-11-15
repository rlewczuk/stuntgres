package exec

import (
	"fmt"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"
)

func (c *Context) OpenXML2XPathTable(n plan.InstalledXML2XPathTableExpr) (expr.SourceCursor, error) {
	if err := EvaluationContext(c); err != nil {
		return expr.SourceCursor{}, err
	}
	host := c.LiveHost()
	if host == nil {
		return expr.SourceCursor{}, fmt.Errorf("xpath_table lacks statement scope")
	}
	if err := host.Contrib().ValidateXML2XPathTable(n); err != nil {
		return expr.SourceCursor{}, err
	}
	return n.XML2XPathTable.OpenSource(c)
}
