package engine

import (
	"strings"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/control"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/dump"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/largeobject"
	"stuntgres/internal/engine/partition"
	"stuntgres/internal/engine/partitioncmds"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/engine/tablecmds"
	"stuntgres/internal/engine/typecmds"
	"stuntgres/internal/engine/typedef"
	"stuntgres/internal/parser"

	"stuntgres/internal/sqlstate"
)

// Restore's statement allow-list: one admit entry per statement kind. A
// kind no entry admits is rejected with control's rejection text.

type restoreAdmitFunc = func(*restoreRun, *session.Operation, parser.Statement) (control.Admission, error)

// restoreAdmitChecked admits a statement of kind T that check accepts.
func restoreAdmitChecked[T parser.Statement](check func(*restoreRun, *session.Operation, T) error) restoreAdmitFunc {
	return func(r *restoreRun, op *session.Operation, stmt parser.Statement) (control.Admission, error) {
		s, ok := stmt.(T)
		if !ok {
			return control.NotHandled, nil
		}
		if err := check(r, op, s); err != nil {
			return control.NotHandled, err
		}
		return control.Admitted, nil
	}
}

// restoreAdmitReplayed consumes a statement of kind T that replay applied
// itself; it does not execute.
func restoreAdmitReplayed[T parser.Statement](replay func(*restoreRun, *session.Operation, T) error) restoreAdmitFunc {
	return func(r *restoreRun, op *session.Operation, stmt parser.Statement) (control.Admission, error) {
		s, ok := stmt.(T)
		if !ok {
			return control.NotHandled, nil
		}
		if err := replay(r, op, s); err != nil {
			return control.NotHandled, err
		}
		return control.Consumed, nil
	}
}

// Only the ordinary validated creation setting is part of the dump language.
// It grants no replay privilege and cannot smuggle other session configuration.
func admitRestoreTableMethodSetting(_ *restoreRun, _ *session.Operation, s *parser.Set) error {
	if s.Name.Text != "default_table_access_method" || s.Local || s.Default || s.FromCurrent || s.Interval != nil || len(s.Values) != 1 {
		return sqlstate.New("0A000", "restore accepts only explicit table access method creation settings")
	}
	return nil
}

// restoreAdmitForeignDDL admits declarations, owner transfers and the selected
// deferred default repairs. Binding validates each repair's actual eligibility.
func restoreAdmitForeignDDL(r *restoreRun, op *session.Operation, stmt parser.Statement) (control.Admission, error) {
	s, ok := stmt.(*parser.ForeignDDL)
	if !ok {
		return control.NotHandled, nil
	}
	if s.Action == "import" {
		return control.NotHandled, sqlstate.New("0A000", "restore cannot replay IMPORT FOREIGN SCHEMA")
	}
	if s.Action == "create" && !s.IfExists && !s.IfNotExists {
		switch s.Kind {
		case "wrapper", "server", "mapping":
			return control.Admitted, nil
		case "table":
			if s.Table != nil {
				if err := admitRestoreCreateTable(r, op, s.Table); err != nil {
					return control.NotHandled, err
				}
				return control.Admitted, nil
			}
		}
	}
	if s.Action == "alter" &&
		s.Owner != nil &&
		!s.IfExists &&
		len(s.Support) == 0 &&
		!s.VersionSet &&
		len(s.Options) == 0 &&
		len(s.TableActions) == 0 &&
		s.Inner == nil &&
		s.NewName.Text == "" {
		switch s.Kind {
		case "wrapper", "server", "table":
			return control.Admitted, nil
		}
	}
	if s.Action == "alter" && s.Kind == "wrapper" && len(s.Name.Parts) == 1 && s.NewName.Text != "" &&
		!s.IfExists && !s.IfNotExists && s.Owner == nil && s.Inner == nil && s.Table == nil &&
		len(s.Support) == 0 && !s.VersionSet && len(s.Options) == 0 && len(s.TableActions) == 0 && len(s.ColumnOptions) == 0 {
		auth, err := core.OperationAuthorization(op)
		if err != nil {
			return control.NotHandled, err
		}
		address := auth.Catalog.NameAddress(ids.NameKey{ClassID: ids.ForeignWrapperClassID, Name: s.Name.Parts[0].Text})
		if wrapper, ok := auth.Catalog.Foreign(address); ok && wrapper.Origin != nil &&
			(wrapper.Origin.Installation.Implementation == extension.StockFileFDW || wrapper.Origin.Installation.Implementation == extension.StockPostgresFDW) {
			var err error
			if wrapper.Origin.Installation.Implementation == extension.StockPostgresFDW {
				err = extension.StockPostgresFDW.ValidateForeign(auth.Catalog, wrapper)
			} else {
				err = extension.StockFileFDW.ValidateForeign(auth.Catalog, wrapper)
			}
			if err != nil {
				return control.NotHandled, err
			}
			return control.Admitted, nil
		}
	}
	if s.Action == "alter" &&
		s.Kind == "table" &&
		s.Inner != nil &&
		!s.IfExists &&
		!s.IfNotExists &&
		s.Owner == nil &&
		len(s.Support) == 0 &&
		!s.VersionSet &&
		len(s.Options) == 0 &&
		len(s.TableActions) == 0 &&
		len(s.ColumnOptions) == 0 &&
		s.NewName.Text == "" {
		return control.AdmitRelationIdentity(r, op, s.Inner)
	}
	if s.Action == "alter" && s.Kind == "table" && len(s.TableActions) != 0 && s.TableActions[0].Column.Text != "" && len(s.TableActions[0].Options) != 0 {
		if err := r.admitForeignAttributeOptions(op, s); err != nil {
			return control.NotHandled, err
		}
		return control.Admitted, nil
	}
	if alteration := restoreForeignDefault(s); alteration != nil {
		if err := dump.RestoreScalar(alteration.Expression, true); err != nil {
			return control.NotHandled, err
		}
		return control.Admitted, nil
	}
	return control.NotHandled, sqlstate.New("0A000", "restore accepts only SQL/MED declarations, owner transfers and deferred foreign defaults")
}

// Keep admission and post-bind validation on the same single-action shape.
// The foreign metadata executor, not ordinary storage ALTER TABLE, runs it.
func restoreForeignDefault(s *parser.ForeignDDL) *parser.AlterTableDefault {
	if s.Action != "alter" || s.Kind != "table" || len(s.Name.Parts) != 2 || s.IfExists || s.IfNotExists ||
		s.Owner != nil || s.Inner != nil || s.Table != nil || s.NewName.Text != "" ||
		len(s.Support) != 0 || s.VersionSet || len(s.Options) != 0 || len(s.ColumnOptions) != 0 || len(s.TableActions) != 1 {
		return nil
	}
	action := s.TableActions[0]
	alteration := action.Default
	if action.Ordinary != nil || action.Column.Text != "" || len(action.Options) != 0 || len(action.ColumnOptions) != 0 ||
		alteration == nil || alteration.Action != parser.SetDefault || alteration.Expression == nil || alteration.Only || len(alteration.Name.Parts) != 0 {
		return nil
	}
	return alteration
}

// admitRestoreAlterOwner admits captured installed-type ownership or pairs an
// ALTER OWNER with the exact fresh type or ordinary table its directive created.
func admitRestoreAlterOwner(r *restoreRun, op *session.Operation, s *parser.AlterOwner) error {
	if s.Kind == parser.AlterOwnerKindStatistics || s.Kind == parser.AlterOwnerKindTablespace {
		return nil // Ordinary execution, under the real replay actor.
	}
	if (s.Kind == parser.AlterOwnerKindDomain || s.Kind == parser.AlterOwnerKindType) && r.cur.typeOwnerPair.Kind == string(s.Kind) {
		return typecmds.RestoreTypeOwner(r.stage, op, s, r.cur.typeOwnerPair)
	}
	if s.Kind == parser.AlterOwnerKindType || s.Kind == parser.AlterOwnerKindDomain {
		return admitRestoreInstalledTypeOwner(r, op, s)
	}
	return partitioncmds.RestoreInheritedOwner(r.stage, op, s, r.cur.ownerPair)
}

func admitRestoreInstalledTypeOwner(r *restoreRun, op *session.Operation, s *parser.AlterOwner) error {
	reject := func() error {
		if s.Kind == parser.AlterOwnerKindDomain {
			return sqlstate.New("0A000", typedef.RestoreTypeOwnerBoundary(string(s.Kind)))
		}
		return sqlstate.New("0A000", table.RestoreInheritedOwnerBoundary)
	}
	if s.IfExists || len(s.Name.Parts) != 2 || s.Target.Identity != "" || s.Target.Name == "" {
		return reject()
	}
	auth, err := core.OperationAuthorization(op)
	if err != nil {
		return err
	}
	namespace := auth.Catalog.NameAddress(ids.NameKey{ClassID: ids.NamespaceClassID, Name: s.Name.Parts[0].Text})
	address := auth.Catalog.NameAddress(ids.NameKey{ClassID: ids.TypeClassID, Namespace: namespace, Name: s.Name.Parts[1].Text})
	typ, ok := auth.Catalog.Type(address)
	if !ok || typ.SQLType.IsArray() || s.Kind == parser.AlterOwnerKindDomain && !typ.SQLType.IsDomain() {
		return reject()
	}
	origin := catalog.DescriptorOrigin(typ)
	if origin == nil || !origin.Valid(typ.Address()) {
		return reject()
	}
	if !r.extensions.ownerReplayValidated {
		if err := extension.ValidateOwnerReplay(op.Context(), auth.Catalog, auth.Roles, r.extensions.owners); err != nil {
			return err
		}
		r.extensions.ownerReplayValidated = true
	}
	for _, record := range r.extensions.owners {
		if record.Name != origin.Installation.Provider {
			continue
		}
		ext, present := auth.Catalog.Extension(origin.Installation.Cohort)
		if record.Present != present {
			continue
		}
		if present {
			ns, ok := auth.Catalog.Namespace(ext.TargetNamespace)
			if !ok || ext.Version != record.Version || ns.Name() != record.Schema {
				continue
			}
			owner, err := auth.Roles.Descriptor(ext.Owner)
			if err != nil {
				return err
			}
			if owner.Name != record.Owner {
				continue
			}
		} else if record.Schema != "" || record.Owner != "" {
			continue
		}
		for _, member := range record.Members {
			if member.Declaration != nil &&
				*member.Declaration == origin.Declaration &&
				member.Version == origin.Installation.Version &&
				member.Kind == "type" &&
				member.Schema == s.Name.Parts[0].Text &&
				member.Name == typ.Name() &&
				member.Signature == "" &&
				member.Owner == s.Target.Name {
				return nil
			}
		}
	}
	return reject()
}

// admitRestoreCreateTable captures and strips the table's foreign keys
// (bound at finish), then runs control's CREATE TABLE check.
func admitRestoreCreateTable(r *restoreRun, op *session.Operation, s *parser.CreateTable) error {
	if declarations := table.ForeignKeyDeclarations(s); len(declarations) != 0 {
		var err error
		r.cur.pending, err = tablecmds.CaptureRestoredForeignKeys(r.stage, op, declarations)
		if err != nil {
			return err
		}
		table.StripRestoreForeignKeys(s)
	}
	return control.CheckCreateTable(s)
}

// admitRestoreAlterTable admits a physical constructor, row-security actions,
// a valid CHECK (with inherited repair authority where needed), or the
// restorable constraint forms.
func admitRestoreAlterTable(r *restoreRun, op *session.Operation, s *parser.AlterTable) error {
	if len(s.Actions) == 1 && s.Actions[0].Action == parser.SetAccessMethod && !s.IfExists && !s.Only && len(s.Name.Parts) == 2 {
		return nil // Only represented method completion; ordinary eligibility and providers apply.
	}
	if table.RestoreRuleMode(s) || table.RestoreTriggerMode(s) {
		return nil // Canonical rule post-data ALTER; normal ownership/staging applies.
	}
	if (table.ColumnStorageOnly(s.Actions) || table.ColumnStatisticsOnly(s.Actions)) && len(s.Actions) == 1 && s.Only && !s.IfExists && len(s.Name.Parts) == 2 {
		return nil
	}
	if !s.IfExists && !s.Only && len(s.Name.Parts) == 2 && len(s.Actions) == 1 && s.Actions[0].Action == parser.SetReplicaIdentity {
		return nil // Post-event identity uses ordinary eligibility and atomic staging.
	}
	if len(s.Actions) == 1 && s.Actions[0].Action == parser.DropColumn {
		return r.admitAttributeRetirement(op, s)
	}
	if _, paired := r.attributes.pairs.Detaches[s]; paired {
		return r.admitAttributeHelperDetach(op, s)
	}
	if r.cur.physicalConstructor != nil || access.RowSecurityActions(s.Actions) {
		delete(r.attributes.pairs.Constraints, s)
		return nil
	}
	if _, paired := r.attributes.pairs.Adds[s]; paired {
		return r.admitAttributeDefinition(op, s)
	}
	if _, paired := r.attributes.pairs.Constraints[s]; paired {
		return r.admitAttributeDefinition(op, s)
	}
	if len(s.Actions) == 1 && s.Actions[0].Action == parser.SetRelationOptions && !s.IfExists && !s.Only && len(s.Name.Parts) == 2 {
		return nil // Execution uses the ordinary bounded validator and private stage.
	}
	if len(s.Actions) == 1 && s.Actions[0].Action == parser.AddCheck && s.Actions[0].Check != nil && !s.Actions[0].Check.NotValid {
		return partitioncmds.RestoreCheck(r.stage, op, s, r.history.generationRepairs)
	}
	return table.RestoreAlterConstraints(s)
}

// admitRestoreDetachPartition captures the teardown a later generated DROP
// TABLE completes.
func admitRestoreDetachPartition(r *restoreRun, op *session.Operation, s *parser.AlterTableDetachPartition) error {
	if s.Mode != parser.DetachOrdinary || s.IfExists || s.Only || len(s.Name.Parts) != 2 || len(s.Partition.Parts) != 2 {
		return sqlstate.New("0A000", "restore accepts only unconditional qualified partition detachments")
	}
	record, err := partitioncmds.CapturePartitionReplayTeardown(r.stage, op, s)
	if err != nil {
		return err
	}
	if record.Target.Domain() != nil {
		r.partitions.teardowns[record.Target.Address] = record
	}
	return nil
}

// admitRestoreDropTable admits only a generated partition replay teardown.
func admitRestoreDropTable(r *restoreRun, op *session.Operation, s *parser.DropTable) error {
	if _, paired := r.attributes.pairs.Teardowns[s]; paired {
		return r.admitAttributeHelperTeardown(op, s)
	}
	if s.IfExists ||
		s.Mode != parser.DropRestrict ||
		len(s.Names) != 1 ||
		len(s.Names[0].Parts) != 2 ||
		(!strings.HasPrefix(s.Names[0].Parts[1].Text, partition.ReplayStem) &&
			!partition.QueuedEmptyReplayName(s.Names[0].Parts[1].Text)) {
		return sqlstate.New("0A000", "restore accepts only generated empty partition replay teardown")
	}
	return partitioncmds.ValidatePartitionReplayTeardown(r.stage, op, s.Names[0], r.partitions.teardowns)
}

// admitRestoreAlterSequence admits OWNED BY, or an identity configuration
// the restored column matches.
func admitRestoreAlterSequence(r *restoreRun, op *session.Operation, s *parser.AlterSequence) error {
	if s.Action == parser.AlterSequenceActionEmpty && len(s.Options) == 1 && s.Options[0].Name == "owned" {
		return nil
	}
	return tablecmds.ValidateRestoreIdentityConfiguration(r.stage, op, s)
}

// admitRestoreSessionAuthorization admits owner directives and DEFAULT.
// A DEFAULT immediately before a captured table creation is its administrator
// switch; other DEFAULT directives end the open generation recipes.
func admitRestoreSessionAuthorization(r *restoreRun, _ *session.Operation, s *parser.SessionAuthorization) error {
	if s.Default {
		next := r.cur.index + 1
		pairedCreation := false
		if next < len(r.statements) && r.cur.priorAuthorization != (authorization.PrincipalRef{}) {
			_, pairedCreation = r.statements[next].(*parser.CreateTable)
		}
		if !pairedCreation {
			r.history.generationRepairs = nil
		}
	}
	if !s.OwnerDirective && !s.Default {
		return sqlstate.New("0A000", "restore accepts only named SET SESSION AUTHORIZATION owner directives or DEFAULT")
	}
	return nil
}

// replayRestoreCatalogUpdate applies a generated retired-constraint,
// attribute-rank, index-policy or ACL repair. NN modes use ordinary ALTER.
func replayRestoreCatalogUpdate(r *restoreRun, op *session.Operation, s *parser.Update) error {
	var err error
	if table.RestoreCatalogName(s.Name, "pg_attribute") {
		for _, assignment := range s.Assignments {
			if assignment.Target.Text == "attstorage" || assignment.Target.Text == "attcompression" || assignment.Target.Text == "attname" {
				return tablecmds.RestoreIndexStorage(r.stage, op, s)
			}
		}
	}
	if _, _, _, ok := largeobject.ACLRepair(s); ok {
		return restoreLargeObjectACL(r.stage, op, s)
	}
	if table.RestoreCatalogName(s.Name, "pg_tablespace") {
		return restoreObjectACL(r.stage, op, s)
	}
	// ACL intent is distinct from array-rank repair even when its strict
	// generated syntax is invalid. Never hand an attacl update to rank replay.
	if table.RestoreCatalogName(s.Name, "pg_attribute") {
		for _, assignment := range s.Assignments {
			if assignment.Target.Text == "attacl" {
				return restoreObjectACL(r.stage, op, s)
			}
		}
	}
	if _, ok := control.ParseObjectACLRepair(s); ok {
		return restoreObjectACL(r.stage, op, s)
	}
	if table.RestoreCatalogName(s.Name, "pg_constraint") {
		err = partitioncmds.RestoreRetiredConstraint(r.stage, op, s, r.history.authority)
	} else {
		err = tablecmds.RestoreAttributeRank(r.stage, op, s)
	}
	return err
}

// replayRestorePhysicalNotNull applies one physical NOT NULL repair; the
// last one hands its relation to a foreign key provider and may defer a
// primary key.
func replayRestorePhysicalNotNull(r *restoreRun, op *session.Operation, s *parser.Delete) error {
	if err := tablecmds.RestorePhysicalNotNull(r.stage, op, s, r.physical.paired); err != nil {
		return err
	}
	if r.physical.paired.Position == len(r.physical.paired.Repairs) {
		var err error
		r.physical.foreignKeyProvider, err = tablecmds.CapturePhysicalForeignKeyProvider(r.stage, op, r.physical.paired.Repairs[0].Relation, r.history.refs)
		if err != nil {
			return err
		}
		if r.physical.paired.Primary == nil {
			r.physical.deferred = r.physical.paired
			r.physical.deferred.OwnerDirective = false
		}
		r.physical.paired = nil
	}
	return nil
}
