# internal/engine/schemadef

Schema-level pure decisions and stagers use the same private stage.
The package reuses [ddl](../ddl/README.md)'s authority, authorization view,
Host capabilities and staging contract rather than defining another execution
or transaction layer.

## What it owns

- Schema and namespace decisions, creation, alteration and drop staging.
- Database creation and alteration decisions, options and collation versions.
- Tablespace decisions, information and default/temporary tablespace policy.
- Extended statistics creation, identity changes, targets and drop staging.
- Text-search configuration and parser decisions and stagers.
- LOAD, CHECKPOINT and SECURITY LABEL decisions.

Feature hosts embed ddl capabilities and add only the services these decisions
need. Checks use the authority's paired authorization view; accepted changes go
through the caller's existing private stage.

## Boundaries

This package owns no Engine, statement scope, lock admission or publication.
Host methods follow ddl's caller-held lock rule; decisions do not acquire or
release engine locks, start transactions or publish roots. Core owns authority
capture and stage lifecycle; statement families own dispatch, lock/callback
windows and orchestration. The package imports neither core nor cmds packages.
See [schemacmds](../schemacmds/README.md) for schema statement orchestration.

## Testing

Pure decision tests retain small private catalog/role fixtures without an engine.
Composed statement-family tests exercise staging and publication; public SQL
expectations remain in reference packages under
[docs/TESTING.md](../../../docs/TESTING.md).
