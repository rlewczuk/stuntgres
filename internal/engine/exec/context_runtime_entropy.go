package exec

import (
	"crypto/fips140"
	"crypto/rand"
	"fmt"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/sqlstate"
)

func (c *Context) FunctionPgcryptoEntropy(bytes []byte) error {
	if err := c.FunctionContext().Err(); err != nil {
		return err
	}
	_, err := rand.Read(bytes)
	return err
}

func (c *Context) FunctionPgcryptoFIPSMode() bool { return fips140.Enabled() }

func (r installedRuntime) InitializePgcrypto(procedure *catalog.Procedure, ref ids.ObjectRef) error {
	c := r.c
	if c != nil && c.ClosedEvaluation != nil {
		return fmt.Errorf("stuntgres: pgcrypto initialization is unavailable in closed evaluation")
	}
	host, ok := c.LiveHost().(interface {
		InitializePgcrypto(*catalog.Procedure, ids.ObjectRef) error
	})
	if !ok {
		return fmt.Errorf("stuntgres: missing pgcrypto initialization authority")
	}
	return host.InitializePgcrypto(procedure, ref)
}

func (c *Context) CheckPgcryptoBuiltinCrypto() error {
	if c != nil && c.ClosedEvaluation != nil {
		return fmt.Errorf("stuntgres: pgcrypto policy is unavailable in closed evaluation")
	}
	host, ok := c.LiveHost().(interface{ CheckPgcryptoBuiltinCrypto() error })
	if !ok {
		return fmt.Errorf("stuntgres: missing pgcrypto policy authority")
	}
	return host.CheckPgcryptoBuiltinCrypto()
}

// FunctionPgcryptoNotice borrows only the currently executing statement host.
func (c *Context) FunctionPgcryptoNotice(notice sqlstate.Error) {
	if host, ok := c.LiveHost().(interface{ PgcryptoNotice(sqlstate.Error) }); ok {
		host.PgcryptoNotice(notice)
	}
}

func (c *Context) FunctionRandomHolder() (expr.RandomHolder, error) {
	host := c.LiveHost()
	if host == nil {
		return nil, fmt.Errorf("stuntgres: missing random session scope")
	}
	return host.FunctionRandomHolder()
}

func RandomLiteralNull(arg expr.Expr) bool {
	switch e := arg.(type) {
	case plan.LiteralExpr:
		return e.Value.IsNull()
	case plan.CollationExpr:
		return RandomLiteralNull(e.Child)
	case plan.CoercionExpr:
		return RandomLiteralNull(e.Child)
	}
	return false
}

func (c *Context) FunctionUUIDReady() error {
	host := c.LiveHost()
	if host == nil {
		return fmt.Errorf("stuntgres: missing UUID session scope")
	}
	return host.FunctionUUIDReady()
}

func (c *Context) FunctionUUIDTime() int64 { return c.LiveHost().FunctionUUIDTime() }
func (c *Context) FunctionUUIDV1(multicast bool) ([16]byte, error) {
	return c.LiveHost().FunctionUUIDV1(multicast)
}

func (c *Context) FunctionUUIDEntropy(bytes []byte) error { _, err := rand.Read(bytes); return err }
