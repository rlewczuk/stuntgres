package view

import (
	"stuntgres/internal/engine/ddl"
	"stuntgres/internal/engine/ids"
)

// TemporaryOwnership is the capability that names the session whose
// temporary objects a frozen definition may read (see the capability rules
// in package ddl). tablecmds.TableHost implements it.
type TemporaryOwnership interface {
	// TemporaryOwner is the session whose temporary objects auth may read
	// when a definition is frozen; zero without a session.
	TemporaryOwner(auth ddl.Authority) ids.SessionToken
}
