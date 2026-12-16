package restore

import (
	"stuntgres/internal/engine/control"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/regobj"
	"stuntgres/internal/engine/schemacmds"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/parser"
)

type restoreMembershipHistoryKey struct {
	root, extension ids.ObjectRef
	action          string
}

func clearRestoreMembershipHistory(op *session.Operation) {
	replay := core.OperationReplay(op)
	replay.Statement.ExtensionMembershipReplayRoot = ids.ObjectRef{}
	replay.Statement.ExtensionMembershipReplayExtension = ids.ObjectRef{}
	replay.Statement.ExtensionMembershipReplayAction = ""
}

// Only decoded native installation metadata can identify reconstruction rather
// than an ordinary SQL membership event. The executor still performs all normal
// ownership, membership and reciprocal-closure checks for the exact statement.
func prepareRestoreMembershipHistory(r *restoreRun, op *session.Operation, stmt parser.Statement) error {
	clearRestoreMembershipHistory(op)
	s, ok := stmt.(*parser.AlterExtension)
	if !ok || len(r.extensions.owners) == 0 || s.Action != parser.AlterExtensionActionAdd && s.Action != parser.AlterExtensionActionDrop {
		return nil
	}
	e := r.stage
	e.Mu.Lock()
	defer e.Mu.Unlock()
	auth, err := e.AuthorizationLocked(op)
	if err != nil {
		return err
	}
	ext, ok := auth.Catalog.Extension(auth.Catalog.NameAddress(ids.NameKey{ClassID: ids.ExtensionClassID, Name: s.Name.Text}))
	if !ok {
		return nil // Preserve the ordinary executor's missing-object diagnostic.
	}
	host := schemacmds.RoutineHost{DDLHost: core.DDLHost{E: e, Op: op}}
	root, err := regobj.ResolveExtensionMember(host, auth, s.Member, op.Session.DatabaseName)
	if err != nil || !control.NativeMembershipHistoryReplay(auth.Catalog, r.extensions.owners, root, ext, string(s.Action)) {
		return nil
	}
	key := restoreMembershipHistoryKey{root: auth.Ref(root.Address()), extension: auth.Ref(ext.Address()), action: string(s.Action)}
	if r.extensions.membershipHistoryRepairs[key] {
		return nil
	}
	if r.extensions.membershipHistoryRepairs == nil {
		r.extensions.membershipHistoryRepairs = make(map[restoreMembershipHistoryKey]bool)
	}
	r.extensions.membershipHistoryRepairs[key] = true
	replay := core.OperationReplay(op)
	replay.Statement.ExtensionMembershipReplayRoot = key.root
	replay.Statement.ExtensionMembershipReplayExtension = key.extension
	replay.Statement.ExtensionMembershipReplayAction = string(s.Action)
	return nil
}
