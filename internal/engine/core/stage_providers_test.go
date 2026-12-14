package core_test

import (
	"context"
	"strings"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/fdw"
	"stuntgres/internal/engine/hostroutine"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/sepgsql"
)

func stageProvidersSourceEngine(t *testing.T) *core.Engine {
	t.Helper()
	src := engine.New()
	wrapper, err := fdw.ValidateWrapper(fdw.WrapperDefinition{
		HandlerName: catalog.ForeignFunctionName{Name: "stage_handler"},
		Wrapper:     &fdwUnitWrapper{},
	})
	if err != nil {
		t.Fatal(err)
	}
	validator, err := fdw.ValidateValidator(fdw.ValidatorDefinition{
		Name:     catalog.ForeignFunctionName{Name: "stage_validator"},
		Validate: func(context.Context, catalog.ForeignObjectKind, []catalog.ForeignOption) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := src.InstallForeignDefinitions(nil, []fdw.WrapperDefinition{wrapper}, []fdw.ValidatorDefinition{validator}, nil, nil); err != nil {
		t.Fatal(err)
	}
	hostRuntime, err := hostroutine.New(enginetest.HostOwnerDefinition(nil))
	if err != nil {
		t.Fatal(err)
	}
	if err := src.InstallHostDefinitions([]*hostroutine.Runtime{hostRuntime}); err != nil {
		t.Fatal(err)
	}
	policy, err := sepgsql.Compile(sepgsql.SimulationConfig{
		InstallSQL: true,
		Policy: sepgsql.Policy{
			ID:               "stage-providers",
			Version:          "1",
			Contexts:         []string{"A", "P", "U"},
			InitialContext:   "A",
			UnlabeledContext: "U",
			DefaultSpec:      "db_database * P\n",
			Rules:            []sepgsql.Rule{{Source: "A", Target: "*", Class: "*", Allow: []string{"*"}}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := src.InstallSepgsqlSimulation(policy, true); err != nil {
		t.Fatal(err)
	}
	return src
}

func foreignProcedure(t *testing.T, e *core.Engine, name string, sig catalog.ProcedureSignature) *catalog.Procedure {
	t.Helper()
	key := ids.NameKey{
		ClassID:   ids.ProcedureClassID,
		Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: ids.PublicNamespaceOID},
		Name:      name,
		Signature: string(sig),
	}
	addr := e.Catalog.State.NameAddress(key)
	if addr == (ids.ObjectAddress{}) {
		t.Fatalf("missing foreign procedure %q", name)
	}
	return e.Catalog.State.MustProcedure(addr)
}

func sepgsqlProcedure(e *core.Engine, symbol string) *catalog.Procedure {
	sig, _, _, _ := catalog.SepgsqlDeclaration(symbol)
	key := ids.NameKey{
		ClassID:   ids.ProcedureClassID,
		Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: ids.PGCatalogNamespaceOID},
		Name:      symbol,
		Signature: string(sig),
	}
	addr := e.Catalog.State.NameAddress(key)
	if addr == (ids.ObjectAddress{}) {
		return nil
	}
	return e.Catalog.State.MustProcedure(addr)
}

func TestInstallStageProviders(t *testing.T) {
	src := stageProvidersSourceEngine(t)
	srcHandler := foreignProcedure(t, src, "stage_handler", catalog.ForeignHandlerSignature)
	srcValidator := foreignProcedure(t, src, "stage_validator", catalog.ForeignValidatorSignature)
	srcGetcon := sepgsqlProcedure(src, "sepgsql_getcon")
	if srcGetcon == nil || srcGetcon.Sepgsql == nil {
		t.Fatal("source engine missing sepgsql_getcon declaration")
	}

	t.Run("validation", func(t *testing.T) {
		var nilEngine *core.Engine
		if err := nilEngine.InstallStageProviders(src, core.StageProvidersReplacement); err == nil || !strings.HasPrefix(err.Error(), "stuntgres:") {
			t.Fatalf("nil destination: got %v, want stuntgres error", err)
		}
		dst := engine.New()
		if err := dst.InstallStageProviders(nil, core.StageProvidersReplacement); err == nil || !strings.HasPrefix(err.Error(), "stuntgres:") {
			t.Fatalf("nil source: got %v, want stuntgres error", err)
		}
		for _, mode := range []core.StageProviderMode{0, core.StageProviderMode(99)} {
			if err := dst.InstallStageProviders(src, mode); err == nil || !strings.HasPrefix(err.Error(), "stuntgres:") {
				t.Fatalf("invalid mode %d: got %v, want stuntgres error", mode, err)
			}
		}
	})

	t.Run("replacement_mode", func(t *testing.T) {
		dst := engine.New()
		if err := dst.InstallStageProviders(src, core.StageProvidersReplacement); err != nil {
			t.Fatal(err)
		}
		dstHandler := foreignProcedure(t, dst, "stage_handler", catalog.ForeignHandlerSignature)
		dstValidator := foreignProcedure(t, dst, "stage_validator", catalog.ForeignValidatorSignature)
		if dstHandler.Foreign == nil || dstHandler.Foreign == srcHandler.Foreign {
			t.Fatal("replacement foreign handler aliased source token")
		}
		if dstValidator.Foreign == nil || dstValidator.Foreign == srcValidator.Foreign {
			t.Fatal("replacement foreign validator aliased source token")
		}
		if len(dst.Catalog.HostRuntimes) != len(src.Catalog.HostRuntimes) || dst.Catalog.HostRuntimes[0] == src.Catalog.HostRuntimes[0] {
			t.Fatal("replacement host runtime aliased source runtime")
		}
		if dst.Sepgsql != src.Sepgsql || dst.Catalog.Sepgsql != src.Sepgsql {
			t.Fatal("replacement mode did not register sepgsql policy")
		}
		if proc := sepgsqlProcedure(dst, "sepgsql_getcon"); proc != nil {
			t.Fatalf("replacement mode installed SQL declaration %v", proc.Address())
		}
		if label := dst.Catalog.State.SecurityLabel(catalog.SecurityLabelKey{Object: dst.Catalog.DatabaseAddress(), Provider: "selinux"}); label != nil {
			t.Fatalf("replacement mode installed seed label %+v", label)
		}
	})

	t.Run("template_mode", func(t *testing.T) {
		dst := engine.New()
		if err := dst.InstallStageProviders(src, core.StageProvidersTemplate); err != nil {
			t.Fatal(err)
		}
		dstHandler := foreignProcedure(t, dst, "stage_handler", catalog.ForeignHandlerSignature)
		dstValidator := foreignProcedure(t, dst, "stage_validator", catalog.ForeignValidatorSignature)
		if dstHandler.Foreign == nil || dstHandler.Foreign == srcHandler.Foreign {
			t.Fatal("template foreign handler aliased source token")
		}
		if dstValidator.Foreign == nil || dstValidator.Foreign == srcValidator.Foreign {
			t.Fatal("template foreign validator aliased source token")
		}
		if len(dst.Catalog.HostRuntimes) != len(src.Catalog.HostRuntimes) || dst.Catalog.HostRuntimes[0] == src.Catalog.HostRuntimes[0] {
			t.Fatal("template host runtime aliased source runtime")
		}
		if dst.Sepgsql != src.Sepgsql || dst.Catalog.Sepgsql != src.Sepgsql {
			t.Fatal("template mode did not register sepgsql policy")
		}
		dstGetcon := sepgsqlProcedure(dst, "sepgsql_getcon")
		if dstGetcon == nil || dstGetcon.Sepgsql == nil {
			t.Fatal("template mode did not install sepgsql_getcon declaration")
		}
		if dstGetcon.Sepgsql == srcGetcon.Sepgsql {
			t.Fatal("template mode aliased source sepgsql routine token")
		}
		label := dst.Catalog.State.SecurityLabel(catalog.SecurityLabelKey{Object: dst.Catalog.DatabaseAddress(), Provider: "selinux"})
		if label == nil || label.Label != "P" {
			t.Fatalf("template mode seed label: got %+v, want P", label)
		}
	})

	t.Run("first_error_short_circuit", func(t *testing.T) {
		t.Run("foreign_error_stops_before_host_and_sepgsql", func(t *testing.T) {
			dst := engine.New()
			if err := dst.InstallForeignDefinitions(src.Foreign.Definitions()); err != nil {
				t.Fatal(err)
			}
			err := dst.InstallStageProviders(src, core.StageProvidersTemplate)
			if err == nil || !strings.Contains(err.Error(), "foreign procedure signature already installed") {
				t.Fatalf("got %v, want foreign collision error", err)
			}
			if len(dst.Catalog.HostRuntimes) != 0 {
				t.Fatal("host definitions installed after foreign error")
			}
			if dst.Sepgsql != nil {
				t.Fatal("sepgsql installed after foreign error")
			}
		})

		t.Run("host_error_stops_before_sepgsql", func(t *testing.T) {
			dst := engine.New()
			if err := dst.InstallHostDefinitions(src.Catalog.HostRuntimes); err != nil {
				t.Fatal(err)
			}
			err := dst.InstallStageProviders(src, core.StageProvidersTemplate)
			if err == nil || !strings.Contains(err.Error(), "host inventory already installed") {
				t.Fatalf("got %v, want host inventory error", err)
			}
			if dst.Sepgsql != nil {
				t.Fatal("sepgsql installed after host error")
			}
		})

		t.Run("sepgsql_error_returned_after_foreign_and_host", func(t *testing.T) {
			dst := engine.New()
			if err := dst.InstallSepgsqlSimulation(src.Sepgsql, true); err != nil {
				t.Fatal(err)
			}
			err := dst.InstallStageProviders(src, core.StageProvidersTemplate)
			if err == nil || !strings.Contains(err.Error(), "sepgsql bootstrap declaration collision") {
				t.Fatalf("got %v, want sepgsql collision error", err)
			}
			_ = foreignProcedure(t, dst, "stage_handler", catalog.ForeignHandlerSignature)
			if len(dst.Catalog.HostRuntimes) != len(src.Catalog.HostRuntimes) {
				t.Fatal("expected foreign and host installations to precede sepgsql")
			}
		})
	})
}
