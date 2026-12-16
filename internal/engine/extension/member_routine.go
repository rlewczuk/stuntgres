package extension

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqlstate"
)

// routineExists is the diagnostic of a released CREATE FUNCTION whose name and
// argument types are taken. context is the script context; "" reports none.
func routineExists(name, context string) *sqlstate.Error {
	err := sqlstate.New("42723", fmt.Sprintf(`function "%s" already exists with same argument types`, name))
	err.Context = context
	return err
}

// checkRoutineName reports routineExists(d.Name(), context) when d's name key is taken.
func checkRoutineName(stage Stage, d *catalog.Procedure, context string) error {
	if stage.LookupName(catalog.DescriptorNameKey(d)) != (ids.ObjectAddress{}) {
		return routineExists(d.Name(), context)
	}
	return nil
}

// stageRoutine checks d's name key, then creates d.
func stageRoutine(stage Stage, d *catalog.Procedure, context string) error {
	if err := checkRoutineName(stage, d, context); err != nil {
		return err
	}
	return stage.Create(d)
}

// cDisplay is the display of a C-language member routine in $libdir/library.
func cDisplay(library, source string) catalog.RoutineDisplay {
	return catalog.RoutineDisplay{Language: catalog.CRoutineLanguage, Source: source, Binary: "$libdir/" + library, HasBinary: true}
}
