package spq

import (
	"context"
	"fmt"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/pgsession"
)

// DropCluster forgets the cluster named by host and port (SPQXclusterDrop).
func DropCluster(host, port string) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("libspq: internal error: %v", r)
		}
	}()
	target, err := resolve([]Option{{Keyword: "host", Val: &host}, {Keyword: "port", Val: &port}})
	if err != nil {
		return err
	}
	return dropCluster(target.cluster)
}

func (c *Conn) controlReady(needIdleTx bool) bool {
	c.clearError()
	if c.status != ConnectionOK {
		c.appendError("no connection to the server")
		return false
	}
	if c.async != asyncIdle {
		c.appendError("cannot reset, dump or restore the database while a command is in progress")
		return false
	}
	if needIdleTx && c.xact != TransIdle {
		c.appendError("cannot reset or restore the database inside a transaction block")
		return false
	}
	return true
}

func (c *Conn) controlError(err error) {
	d := pgsession.Diagnostic(err)
	var storage [6]ErrorField
	fields := storage[:0]
	for _, f := range [...]ErrorField{
		{'S', d.Severity}, {'V', d.SeverityUnlocalized}, {'C', d.Code},
		{'M', d.Message}, {'D', d.Detail}, {'H', d.Hint},
	} {
		if f.Value != "" {
			fields = append(fields, f)
		}
	}
	c.errMsg = append(c.errMsg, FormatError(fields, "", c.clientEnc, true, ErrorsDefault, c.showContext)...)
}

// ResetDatabase wipes the connected database (SPQXreset). False sets ErrorMessage.
func (c *Conn) ResetDatabase() bool {
	defer c.recoverCall()
	if !c.controlReady(true) {
		return false
	}
	if err := engine.Reset(context.Background(), core.EngineOf(c.link.Load().es)); err != nil {
		c.controlError(err)
		return false
	}
	return true
}
