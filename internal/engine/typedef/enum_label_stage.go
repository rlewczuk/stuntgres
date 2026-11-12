package typedef

import (
	"fmt"
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ddl"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"

	"stuntgres/internal/sqlstate"
)

// EnumLabelEdit is the outcome of staging ALTER TYPE ... ADD or RENAME VALUE.
type EnumLabelEdit struct {
	Skipped bool  // IF NOT EXISTS met an existing label; nothing was staged
	Added   bool  // a member was added
	Member  int64 // the added member's identity
}

// StageAlterEnumLabelLocked stages old with its labels edited. The caller owns
// the enum journal.
func StageAlterEnumLabelLocked(h StageHost, old *catalog.Type, alter *parser.AlterEnum) (EnumLabelEdit, error) {
	members := old.SQLType.EnumMembers()
	oldIndex, newIndex := -1, -1
	for i, m := range members {
		if m.Label == alter.Old.Text {
			oldIndex = i
		}
		if m.Label == alter.Label.Text {
			newIndex = i
		}
	}
	if alter.Rename && oldIndex < 0 {
		return EnumLabelEdit{}, sqlstate.New("22023", fmt.Sprintf(`"%s" is not an existing enum label`, alter.Old.Text))
	}
	if newIndex >= 0 {
		if !alter.Rename && alter.IfNotExists {
			ddl.Notice(h, "42710", fmt.Sprintf(`enum label "%s" already exists, skipping`, alter.Label.Text))
			return EnumLabelEdit{Skipped: true}, nil
		}
		return EnumLabelEdit{}, sqlstate.New("42710", fmt.Sprintf(`enum label "%s" already exists`, alter.Label.Text))
	}
	var edit EnumLabelEdit
	if alter.Rename {
		members[oldIndex].Label = alter.Label.Text
	} else {
		at := len(members)
		if alter.Neighbor.Pos.Character != 0 {
			at = -1
			for i, m := range members {
				if m.Label == alter.Neighbor.Text {
					at = i
					break
				}
			}
			if at < 0 {
				return EnumLabelEdit{}, sqlstate.New("22023", fmt.Sprintf(`"%s" is not an existing enum label`, alter.Neighbor.Text))
			}
			if !alter.Before {
				at++
			}
		}
		member, err := h.AllocateEnumMember()
		if err != nil {
			return EnumLabelEdit{}, err
		}
		order := enumInsertionOrder(members, at)
		members = slices.Insert(members, at, sqltype.EnumMember{ID: member, Label: alter.Label.Text, SortOrder: order})
		edit = EnumLabelEdit{Added: true, Member: member}
	}
	typ, err := sqltype.EnumWithMembers(old.SQLType.ID(), old.Name(), old.SQLType.SQLName(), members)
	if err != nil {
		return EnumLabelEdit{}, err
	}
	revision, err := h.Revision()
	if err != nil {
		return EnumLabelEdit{}, err
	}
	next := *old
	next.SQLType = typ
	next.ObjectRevision = revision
	if err := h.Stage().Replace(&next); err != nil {
		return EnumLabelEdit{}, err
	}
	ddl.RecordCommand(h.Stage(), "ALTER TYPE", next.Address())
	return edit, nil
}
