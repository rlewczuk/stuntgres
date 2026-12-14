package core

import "fmt"

// StageProviderMode selects whether stage provider installation registers
// providers only for replacement or also installs template SQL declarations.
type StageProviderMode uint8

const (
	// StageProvidersReplacement registers foreign, host routine and sepgsql
	// providers on a private replacement or restore stage without installing
	// sepgsql SQL declarations or seed labels.
	StageProvidersReplacement StageProviderMode = iota + 1
	// StageProvidersTemplate registers foreign, host routine and sepgsql
	// providers on a private template seed and installs sepgsql SQL declarations
	// and seed labels when configured.
	StageProvidersTemplate
)

// InstallStageProviders installs foreign, host routine and sepgsql providers
// from source onto a fresh unpublished destination engine in fixed order.
func (e *Engine) InstallStageProviders(source *Engine, mode StageProviderMode) error {
	if e == nil || source == nil {
		return fmt.Errorf("stuntgres: nil stage provider engine")
	}
	var installSQL bool
	switch mode {
	case StageProvidersReplacement:
		installSQL = false
	case StageProvidersTemplate:
		installSQL = true
	default:
		return fmt.Errorf("stuntgres: invalid stage provider mode %d", mode)
	}
	if err := e.InstallForeignDefinitions(source.Foreign.Definitions()); err != nil {
		return err
	}
	if err := e.InstallHostDefinitions(source.Catalog.HostRuntimes); err != nil {
		return err
	}
	return e.InstallSepgsqlSimulation(source.Sepgsql, installSQL)
}
