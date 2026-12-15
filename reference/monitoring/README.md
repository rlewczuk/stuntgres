# reference/monitoring

Dual-mode scenarios for session/backend activity, cumulative statistics views,
database/xact statistics, statistics snapshots/resets, GSSAPI/SSL/WAL/SLRU/IO/recovery/replication
monitoring and database-drop observers. Runtime GUC settings belong to
[session_state](../session_state/README.md#testing); cumulative relation/function
view families to [statistics](../statistics/README.md#testing).

## Testing

Follow [docs/TESTING.md](../../docs/TESTING.md). `TestMain` uses
`fixture.Main(m, fixture.WithPgStatStatements(), fixture.WithLogicalWAL())` for
genuine oracle producers; SQL objects are installed explicitly.

- Monitor actual native attachments and represented state without fabricating
  senders/receivers or unavailable endpoints. Native logical estimates and
  PostgreSQL physical counters have independent expectations; identities,
  metadata, authority and lifetime remain exact.
- Cumulative none/cache/snapshot cuts are reader-owned. Clearing a cut does not
  publish pending writer work. Establish real setup baselines and observe
  ordinary publication independently before expecting a refreshed reader.
  Runtime statistics and collector history are not logical dump contents.
- Concurrent detach uses the fixture's committed pending-edge and virtual
  completion observers. Ordinary detach uses the parent AX fairness probe.
  Prepare held statements before admission and join canceled workers before
  inspecting the retained graph. Native replacement and replay controls stay
  explicit phases of the shared SQL scenarios.
- Shared helpers (`fixture.SettingsOptionsFlags`, `fixture.ReplicationSentinel`)
  live in [fixture](../fixture/README.md#helpers).

Run a family with `make check RUN='...'`; add `REFERENCE=1` for the oracle.

- Monitoring and statistics families: `RUN='^TestReference(Backend|PGStat|SessionActivity|StatDatabase|StatsSnapshot|StatsReset|DatabaseDrop)'`
- Partition detach lifecycle uses `RUN='^TestReferencePartitionDetach'`.
