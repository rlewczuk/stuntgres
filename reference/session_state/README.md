# reference/session_state

Dual-mode scenarios for runtime settings, GUC inventories, session transaction
controls and savepoints. See [monitoring](../monitoring/README.md#testing) for
session and statistics monitoring, [dblink](../dblink/README.md#testing) for
timeouts and message batches, and [extension_cube](../extension_cube/README.md#testing)
for physical-session adapters and settings call-output labels. Wire and session
protocols belong to [sessions](../sessions/README.md#testing), transaction
characteristics to [locking_transactions](../locking_transactions/README.md#testing),
and cumulative relation and function views to [statistics](../statistics/README.md#testing).

## Testing

Follow [docs/TESTING.md](../../docs/TESTING.md).
The package uses `fixture.Main(m, fixture.WithPgStatStatements(), fixture.WithLogicalWAL())`
for genuine oracle producers; SQL objects are installed explicitly.

Settings-only native simulations are not physical WAL, logging, replication,
page placement or background-worker facilities.

- Helpers: `settings_adapter_helpers_test.go`,
  `settings_authenticated_helpers_test.go`, `settings_local_helpers_test.go` and
  family `*_helpers_test.go`. Shared fixture helpers (`SettingsPhysical`,
  `SettingsIntegralMetadata`, `SettingsTextMetadata`, `LocalReferenceSelect`,
  `SettingsOptionsFlags`, `ReplicationSentinel`, `SettingsDefinitionsForTest`,
  `StatisticsSettingsCheckMetadata`, `BatchSet`/`BatchReadSet`/`BatchSets`,
  `NoticeWitnesses`/`NoticesInternalDebug`) are documented in the
  [fixture README](../fixture/README.md#helpers).
- Transaction controls use `fixture.NewControlsReferenceFixture` to keep the
  session owner and observer pinned. For pre-canceled controls, distinguish a
  healthy borrower that still needs rollback from a retired physical borrower.
  Confirm the surviving rows through the observer and a fresh borrower.
- `TestReferenceSettingsPrivilegeAndTimeoutOracle` and
  `TestReferenceSettingsLocalPrivilegeOracle` carry the legacy `reference` build
  tag and run only with `REFERENCE=1`; a native no-match run is not evidence.

Run a family with `make check RUN='...'`; add `REFERENCE=1` for the oracle.

- Settings: `RUN='^TestReferenceSettings'`
- Run savepoints and session transaction controls with
  `RUN='^TestReference(Savepoints|TransactionControls|TransactionStaleAbortedCommit)'`.
  This also selects the native transaction control round trip in
  [locking_transactions](../locking_transactions/README.md#testing).
- Default TOAST compression: `RUN='^TestReferenceDefaultToastCompression'`
  (PostgreSQL returns its insertion-time compression algorithm for compressed
  rows; native storage has no compressed producer and returns typed TEXT NULL).

Family-local literal inventories define expected setting rows; avoid duplicating
descriptor counts or feature matrices here. Shared helpers belong to
[fixture](../fixture/README.md#helpers).
