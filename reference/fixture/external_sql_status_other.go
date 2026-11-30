//go:build !linux

package fixture

func (*ExternalSQLWire) CheckClosed() (closed, known bool) {
	return false, false
}
