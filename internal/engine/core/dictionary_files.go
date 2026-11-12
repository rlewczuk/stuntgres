package core

import (
	"stuntgres/internal/engine/tsdict"
)

// DictionaryFiles is captured with dictionary semantic inputs under Engine.Mu.
// The capability itself is immutable startup state and survives catalog changes.
func (h DDLHost) DictionaryFiles() *tsdict.DictionaryFiles { return h.E.TextSearchFiles }
