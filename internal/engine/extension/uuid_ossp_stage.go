package extension

import (
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
)

// Stage installs the uuid-ossp functions into stage, owned by owner,
// allocating identities in member order.
func (p *uuidOsspProvider) Stage(stage Stage, ext *catalog.Extension, owner authorization.PrincipalRef) error {
	ext.Members = make([]ids.ObjectAddress, 0, len(functions.UUIDOsspMembers))
	for _, member := range functions.UUIDOsspMembers {
		oid, err := stage.AllocateOID()
		if err != nil {
			return err
		}
		revision, err := stage.Revision()
		if err != nil {
			return err
		}
		address := ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: oid}
		declaration := catalog.InstalledRoutineDeclaration{Parallel: 's'}
		copy(declaration.ArgumentNames[:], member.ArgumentNames[:])
		proc := &catalog.Procedure{
			ObjectAddress:   address,
			ObjectNamespace: ext.TargetNamespace,
			Extension:       ext.Address(),
			ObjectRevision:  revision,
			ObjectName:      member.Name,
			Signature:       catalog.ProcedureSignature(member.Signature),
			Owner:           owner,
			RoutineKind:     catalog.FunctionRoutine,
			Result:          2950,
			Volatility:      member.Volatility,
			Strict:          true,
			Installed:       declaration,
			Display:         cDisplay("uuid-ossp", member.Name),
			Implementation:  p,
		}
		if err := stageRoutine(stage, proc, ""); err != nil {
			return err
		}
		ext.Members = append(ext.Members, address)
	}
	return nil
}
