# Partitioned index reference tests

Public partitioned-index lifecycle and native-control round trips use the shared
reference fixture with independently specified PostgreSQL outcomes.

## Testing

Run this family with `make check RUN='^TestReferencePGIndex(Partitioned|InvalidForeignReplay|Empty)'`
and the same selector with `REFERENCE=1` for the pinned PostgreSQL oracle.
