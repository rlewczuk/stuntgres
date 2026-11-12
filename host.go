package stuntgres

import (
	"fmt"
	"stuntgres/internal/engine/hostroutine"
)

// Host capabilities execute explicitly supplied compiled Go code, not source
// interpreters or PostgreSQL's C ABI. Register before opening any connector.
type HostName = hostroutine.Name
type HostType = hostroutine.Type

const (
	HostBool   = hostroutine.Bool
	HostInt4   = hostroutine.Int4
	HostInt8   = hostroutine.Int8
	HostText   = hostroutine.Text
	HostHstore = hostroutine.Hstore
)

type HostHstoreEntry = hostroutine.HstoreEntry
type HostHstoreValue = hostroutine.HstoreValue
type HostHstoreMap = hostroutine.HstoreMap
type HostSQLValue = hostroutine.SQLValue
type HostObject = hostroutine.Object
type HostProgramFunc = hostroutine.ProgramFunc
type HostHandlerFunc = hostroutine.HandlerFunc
type HostFromSQLFunc = hostroutine.FromSQLFunc
type HostToSQLFunc = hostroutine.ToSQLFunc
type HostConversionDefinition = hostroutine.ConversionDefinition
type HostProgramDefinition = hostroutine.ProgramDefinition
type HostDefaultDefinition = hostroutine.DefaultDefinition
type HostLanguageDefinition = hostroutine.LanguageDefinition

// RegisterHostLanguage validates and copies a definition without executing any
// application callback. Stable provider/ABI/program versions are application
// promises of compatible semantics and object representation across Drivers.
func (d *Driver) RegisterHostLanguage(definition HostLanguageDefinition) error {
	runtime, err := hostroutine.New(definition)
	if err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.settingsFrozen {
		return fmt.Errorf("stuntgres: host registration after first connector")
	}
	for _, r := range d.hostLanguages {
		if r.Name() == runtime.Name() || r.Provider() == runtime.Provider() {
			return fmt.Errorf("stuntgres: duplicate host language registration")
		}
	}
	d.hostLanguages = append(d.hostLanguages, runtime)
	return nil
}
