package restore

import (
	"context"
	"errors"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/fdw"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/parser"
)

type externalRequirementKey struct {
	kind    string
	handler catalog.ForeignFunctionName
}

func (r *restoreRun) decodeRestoreExternalRequirement(comment string, _ parser.Position) (bool, error) {
	required, recognized, err := fdw.DecodeExternalRequirement(comment)
	if err != nil || !recognized {
		return recognized, err
	}
	key := externalRequirementKey{required.Kind, required.Handler}
	if r.prerequisites.externalRequirements[key] {
		return true, errors.New("stuntgres: duplicate external SQL prerequisite")
	}
	if err := r.stage.Foreign.ValidateExternalRequirement(required); err != nil {
		return true, err
	}
	if r.prerequisites.externalRequirements == nil {
		r.prerequisites.externalRequirements = make(map[externalRequirementKey]bool)
	}
	r.prerequisites.externalRequirements[key] = true
	return true, nil
}

func (r *restoreRun) finishRestoreExternalRequirements(ctx context.Context, _ *session.Operation) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	for _, d := range r.stage.Catalog.Current().UnseededDescriptors() {
		if installation, installed := catalog.OriginInstallation(d); installed &&
			(installation.Provider == "dblink" || installation.Provider == "postgres_fdw") &&
			!r.prerequisites.externalRequirements[externalRequirementKey{kind: installation.Provider}] {
			return errors.New("stuntgres: missing " + installation.Provider + " external SQL prerequisite")
		}
		wrapper, ok := d.(*catalog.ForeignObject)
		if !ok || wrapper.Address().ClassID != ids.ForeignWrapperClassID || wrapper.Handler == (ids.ObjectAddress{}) {
			continue
		}
		p := r.stage.Catalog.State.MustProcedure(wrapper.Handler)
		if p.Foreign != nil &&
			p.Foreign.ExternalProvider != nil &&
			!r.prerequisites.externalRequirements[externalRequirementKey{kind: "handler", handler: p.Foreign.Name}] {
			return errors.New("stuntgres: missing external SQL prerequisite")
		}
	}
	return nil
}
