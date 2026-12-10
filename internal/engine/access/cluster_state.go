package access

import (
	"fmt"
	"strings"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/settings"
)

// RoleStoreImage contains only stable numeric identities and committed content.
// The allocating RoleStore and its ACL provenance remain destination-owned.
type RoleStoreImage struct {
	Graph                                                 authorization.RoleGraphImage
	Revision, NextPrincipal, NextRevision, NextMembership uint64
	Settings                                              []RoleSettingsImage
}

type RoleSettingsImage struct {
	Database ids.OID
	Role     uint64
	Entries  []RoleSetting
}

func (s *RoleStore) ClusterImageLocked() RoleStoreImage {
	image := RoleStoreImage{
		Graph: s.Published.Root.ClusterImage(), Revision: s.Published.Revision,
		NextPrincipal: s.nextPrincipal, NextRevision: s.nextRevision, NextMembership: s.nextMembershipOID,
	}
	for key, row := range s.Published.Settings.Rows() {
		image.Settings = append(image.Settings, RoleSettingsImage{key.Database.ObjectID, key.Role.ID(), row})
	}
	return image
}

// RestoreClusterImageLocked imports the exact committed role publication into a
// private store. No replay session will consume these defaults: its role capture
// intentionally contains only the graph.
func (s *RoleStore) RestoreClusterImageLocked(image RoleStoreImage, view catalog.Read, registry settings.Registry) error {
	if image.Revision == 0 || image.NextRevision < image.Revision ||
		(image.NextRevision == image.Revision && image.Revision != ^uint64(0)) {
		return fmt.Errorf("stuntgres: invalid persisted role revision frontier")
	}
	root, err := image.Graph.Restore(&s.Domain, image.NextPrincipal, image.NextMembership)
	if err != nil {
		return err
	}
	roles := root.Read(authorization.PrincipalRef{})
	var defaults *RoleSettings
	for _, row := range image.Settings {
		var key RoleSettingKey
		if row.Database != 0 {
			key.Database = ids.ObjectAddress{ClassID: ids.DatabaseClassID, ObjectID: row.Database}
			if _, ok := view.Database(key.Database); !ok {
				return fmt.Errorf("stuntgres: unknown database in persisted settings")
			}
		}
		if row.Role != 0 {
			key.Role = s.Domain.Principal(row.Role)
			if _, err := roles.Descriptor(key.Role); err != nil {
				return fmt.Errorf("stuntgres: unknown role in persisted settings")
			}
		}
		if len(row.Entries) == 0 || defaults.Lookup(key) != nil {
			return fmt.Errorf("stuntgres: invalid persisted settings row")
		}
		seen := make(map[string]bool, len(row.Entries))
		for _, entry := range row.Entries {
			name := settings.FoldName(entry.Name)
			definition, err := registry.Lookup(name)
			if (err != nil && !settings.CustomName(name)) || seen[name] || strings.IndexByte(entry.Value, 0) >= 0 {
				return fmt.Errorf("stuntgres: invalid persisted setting")
			}
			if err == nil && settings.DisplayName(definition.Name) != entry.Name {
				return fmt.Errorf("stuntgres: noncanonical persisted setting")
			}
			seen[name] = true
		}
		defaults = defaults.WithRow(key, row.Entries)
	}
	s.PublishLocked(&RoleRecord{Root: root, Revision: image.Revision, Settings: defaults})
	s.InstallPrincipalFrontierLocked(image.NextPrincipal)
	s.InstallRevisionFrontierLocked(image.NextRevision)
	s.InstallMembershipFrontierLocked(image.NextMembership)
	return nil
}
