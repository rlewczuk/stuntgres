package lockcheck

// legacy lists the functions whose name does not yet declare their Engine.Mu
// contract. Each entry gives the contract the function really has. The table
// may only shrink: a rename or a conversion deletes its entries.
var legacy = map[string]contract{
	// Held on entry, released on every return: to be renamed …AndUnlock.
	"core.Engine.ExecutePreparedCTECommandsLocked": cConsume,
	// Held on entry, released only when the bool result is true.
	"core.Statements.ExecuteLocked":         cConsumeIfTrue,
	"engine.familyStatements.ExecuteLocked": cConsumeIfTrue,
	// Held on entry and on return, released inside: to be renamed …Relock.
	"core.Engine.materializePolicySourcesLocked": cRelock,
	"core.Engine.waitOriginReleaseLocked":        cRelock,
}
