package session

import (
	"reflect"
	"testing"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/settings"
)

func TestSettingsMaskedDefaultOwnership(t *testing.T) {
	for _, commit := range []bool{false, true} {
		for _, originalPresent := range []bool{false, true} {
			// The formatted default deliberately loses precision. Masking must
			// preserve captured typed precision and never reparse that display.
			captured := settings.Value{Number: 1.234567891234}
			s := &SettingsStore{
				Defaults:     map[string]string{"x": "1.23457"},
				DefaultTyped: map[string]settings.Value{"x": captured},
				Values:       map[string]string{}, Typed: map[string]settings.Value{},
			}
			if originalPresent {
				s.Restore("x", settingOverride{Present: true, Text: "2", Typed: settings.Value{Number: 2}})
			}
			original := s.override("x")
			s.Touch("x", SettingSet)
			s.Restore("x", settingOverride{}) // RESET/SET DEFAULT/null set_config.
			if s.override("x").Present {
				t.Fatal("reset itself created session source")
			}
			s.Touch("x", SettingLocal)
			s.Restore("x", settingOverride{Present: true, Text: "3", Typed: settings.Value{Number: 3}})
			action := s.Actions["x"]
			if !reflect.DeepEqual(action.original, original) || !action.candidate.Present || action.candidate.Text != "1.23457" || !reflect.DeepEqual(action.candidate.Typed, captured) {
				t.Fatal("masked default lost candidate/original ownership", action)
			}
			mark := s.Savepoint()
			s.Touch("x", SettingSet)
			s.Restore("x", settingOverride{Present: true, Text: "4", Typed: settings.Value{Number: 4}})
			s.RestoreSavepointLocked(mark, authorization.RoleState{})
			if !reflect.DeepEqual(s.Actions["x"], action) || s.Value("x") != "3" {
				t.Fatal("savepoint did not restore masked candidate")
			}
			s.FinishTransaction(commit)
			want := original
			if commit {
				want = settingOverride{Present: true, Text: "1.23457", Typed: captured}
			}
			if !reflect.DeepEqual(s.override("x"), want) || s.Actions != nil || !reflect.DeepEqual(s.DefaultTyped["x"], captured) {
				t.Fatalf("commit=%v originalPresent=%v got=%+v want=%+v", commit, originalPresent, s.override("x"), want)
			}
		}
	}
}

func TestClientPlaceholderMaskedResetSurvivesRoutineMerge(t *testing.T) {
	const name = "auto_explain.log_min_duration"
	registry, err := settings.NewRegistry(nil, false).WithStartupOptions([]string{name + "=41ms"})
	if err != nil {
		t.Fatal(err)
	}
	provider := clientPlaceholderProvider{name: "7ms"}
	s := SettingsStore{Values: make(map[string]string)}
	if err := s.Initialize(t.Context(), registry.Definitions(), registry.Order(), provider); err != nil {
		t.Fatal(err)
	}
	if err := s.CapturePersistedDefaults(t.Context(), registry, nil); err != nil {
		t.Fatal(err)
	}
	var domain authorization.Domain
	if err := s.CaptureClientPlaceholders(t.Context(), registry, provider, domain.Principal(42)); err != nil {
		t.Fatal(err)
	}
	s.Touch(name, SettingSet)
	s.Restore(name, settingOverride{})
	level := s.BeginSettingsSaveLocked()
	s.Touch(name, SettingLocal)
	s.Restore(name, settingOverride{Present: true, Text: "11ms", Typed: settings.Value{Text: "11ms"}})
	s.EndSettingsSaveLocked(level, true)
	warnings, err := s.ActivateAutoExplainLocked(nil, registry, func(string, authorization.PrincipalRef) (bool, error) {
		return false, nil
	})
	if err != nil || len(warnings) != 1 || warnings[0].Code != "42501" {
		t.Fatal("unprivileged startup default was not rejected", err, warnings)
	}
	if got := s.TypedValue(name).Number; got != 11 {
		t.Fatalf("routine merge lost accepted LOCAL value: %v", got)
	}
	s.FinishTransaction(true)
	if got := s.TypedValue(name).Number; got != 41 || s.DefaultSources[name] != DefaultSourceCommandLine {
		t.Fatalf("commit restored an untrusted default: %v (%v)", got, s.DefaultSources[name])
	}
}
