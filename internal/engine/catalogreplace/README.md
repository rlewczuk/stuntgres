# internal/engine/catalogreplace

Pure helpers of catalog replacement (Reset, Restore and database templates): the destination TEMP set and what it retains, identity collision mapping, the remap of imported identities, and the persistent and template catalogs.

## Imports and state

Core calls these helpers while it plans a replacement; control uses one initial-privileges check. The package imports only packages below core and never core, control or a statement family. It holds no mutex, engine pointer or state between calls. A function whose name ends in Locked reads catalog state that the caller keeps stable under Engine.Mu.

## Contract

Core plans identity/principal remapping and destination TEMP retention under the
replacement/engine lock order. Fallible provider repair runs on an isolated
candidate outside the target mutex, followed by exact predecessor revalidation.
Imported identities are reminted; destination-live TEMP identities/resources and
cluster authority follow their owning retention policies, never source handles.
All affected roots are prepared before the no-failure installation window.

## Testing

Package units build catalog states with the fixture in fixture_test.go, a copy of the one package control uses for its Dump tests. Core and root composition tests cover remap, TEMP retention and failure preservation end to end. See [docs/TESTING.md](../../../docs/TESTING.md).
