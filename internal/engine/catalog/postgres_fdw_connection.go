package catalog

// PostgresFDWConnectionOperation identifies a stock postgres_fdw connection
// routine after its installed declaration has been authenticated.
type PostgresFDWConnectionOperation uint8

const (
	PostgresFDWList PostgresFDWConnectionOperation = iota + 1
	PostgresFDWDisconnect
	PostgresFDWDisconnectAll
)
