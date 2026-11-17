package session

import (
	"context"

	"stuntgres/internal/engine/settings"
	"stuntgres/internal/sqltype"

	"stuntgres/internal/sqlstate"
)

// CurrentSettingLocked decodes the evaluated current_setting argument and
// returns the effective value, or a null of typ for a null name or an unknown
// name when missingOK is true. Caller holds Settings.Mu; readRestricted is the
// captured effective-user authority and is never bypassed by missingOK.
func (s *SettingsStore) CurrentSettingLocked(
	ctx context.Context,
	registry settings.Registry,
	typ *sqltype.Descriptor,
	arg sqltype.Value,
	missingOK, readRestricted bool,
) (sqltype.Value, error) {
	output := sqltype.Null(typ)
	if !arg.IsNull() {
		name, err := arg.Text()
		if err != nil {
			return sqltype.Value{}, err
		}
		d, err := s.LookupDefinition(registry, name, false)
		if err != nil {
			if missingOK {
				if err := ctx.Err(); err != nil {
					return sqltype.Value{}, err
				}
				return output, nil
			}
			return sqltype.Value{}, err
		}
		if err := SettingReadAccess(d, name, readRestricted); err != nil {
			return sqltype.Value{}, err
		}
		output = sqltype.String(typ, s.Value(d.Name))
	}
	if err := ctx.Err(); err != nil {
		return sqltype.Value{}, err
	}
	return output, nil
}

// SetConfigInputLocked decodes the evaluated set_config arguments (name,
// value, is_local) into the definition, the setting input (nil resets) and
// the SET LOCAL flag. Caller holds Settings.Mu.
func (s *SettingsStore) SetConfigInputLocked(registry settings.Registry, args [3]sqltype.Value) (settings.Definition, *string, bool, error) {
	if args[0].IsNull() {
		return settings.Definition{}, nil, false, sqlstate.New("22004", "SET requires parameter name")
	}
	local := false
	if !args[2].IsNull() {
		var err error
		local, err = args[2].Boolean()
		if err != nil {
			return settings.Definition{}, nil, false, err
		}
	}
	name, err := args[0].Text()
	if err != nil {
		return settings.Definition{}, nil, false, err
	}
	folded := settings.FoldName(name)
	if s.Invocation && (folded == "role" || folded == "session_authorization") {
		return settings.Definition{}, nil, false, sqlstate.New("42501", "cannot set parameter \""+folded+"\" within security-restricted operation")
	}
	d, err := s.LookupDefinition(registry, name, true)
	if err != nil {
		return settings.Definition{}, nil, false, err
	}
	var input *string
	if !args[1].IsNull() {
		text, err := args[1].Text()
		if err != nil {
			return settings.Definition{}, nil, false, err
		}
		input = &text
	}
	return d, input, local, nil
}
