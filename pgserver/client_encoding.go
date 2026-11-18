package pgserver

import (
	"errors"

	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/sqlstate"
)

func (c *client) refreshEncoding() {
	if c.session != nil {
		c.wire.text.Set(c.session.Settings.ClientEncoding())
	}
}
func (c *client) writeNotices(op *session.Operation) (logical, transport error) {
	c.refreshEncoding()
	for _, notice := range op.DetachNotices() {
		if err := c.wire.notice(notice); err != nil {
			var diagnostic *sqlstate.Error
			if errors.As(err, &diagnostic) {
				return err, nil
			}
			return nil, err
		}
	}
	return nil, nil
}

func (c *client) writeActiveNotices(scope *core.StatementScope) (logical, transport error) {
	if len(scope.Op.Notices) == 0 {
		return nil, nil
	}
	err := scope.ProtocolNotices(func() error {
		logical, transport = c.writeNotices(scope.Op)
		if logical != nil {
			return logical
		}
		return transport
	})
	if transport != nil {
		return nil, transport
	}
	return err, nil
}
