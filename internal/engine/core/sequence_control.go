package core

import "stuntgres/internal/engine/sequence"

func (e *Engine) clearPersistentSequenceMemoryLocked() {
	e.sess.mu.Lock()
	defer e.sess.mu.Unlock()
	read := e.Catalog.Current()
	for _, s := range e.sess.byToken {
		PayloadOf(s).sqlRoutines = nil
		PayloadOf(s).dictionaryMemos = nil
		PayloadOf(s).Sequences.RetainLocked(sequence.OwnTemporary(read, s.SessionToken))
	}
}
