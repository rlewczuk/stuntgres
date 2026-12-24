# pgsession

Package pgsession orchestrates a transport-neutral PostgreSQL protocol session over
one engine session, for pgserver and libspq. It imports engine packages, never
pgserver or the root package. See the [session design](../../docs/design/LIBSPQ-PGSESSION.md).

## Responsibility and ownership

The engine owns SQL execution, prepared objects, portals, codecs and transaction
publication. The transport owner owns connection I/O, admission/authentication,
per-command contexts and native termination (`RequestEnd`, then `WaitEnd`).
Session admission/start performs no authentication or startup protocol output.

One goroutine owns `Session` and its normal/extended/COPY/recovery state; Transport
callbacks run serially on it. The owner supplies each command context, canceled
with `session.UserCancelCause` for logical cancellation or a native FATAL cause
for termination. The independent end watcher does not call Session concurrently.
Extended commands use fresh command-local operations, not operations retained
over idle frontend waits. COPY is synchronous; notifications drain only when idle.

Text conversion uses captured engine encoding authority and shared typed codecs:
decode before name lookup or mutation, encode textual output before publishing
lengths, and leave binary framing and opaque payloads as bytes. Startup diagnostics
do not borrow later runtime authority. Diagnostics/logging retain original
frontend SQL and typed parameter provenance, including through nested execution.

## Borrowed buffers

`Message.Body` belongs to the transport until exactly one `Release`, including
ignored, recovery and unknown messages. Execute is released before execution.
`Transport.Send` bodies and `Observer.CopyInput` bodies are valid only during the
callback; consumers retaining them must copy. COPY keeps at most one borrowed
frame and releases it on every exit. Logical cancellation is consumed at native
record/conversion boundaries; physical/end signals interrupt frame waits.

## Errors and callbacks

`Dispatch` returning nil continues the connection. A returned FATAL ends it:
call `WriteSQLError` only if `FatalAttempted` is false; otherwise stop without
retry, even if the terminal write failed. `FatalAttempted` latches before fallible
terminal work; `FatalSent` means successful flush, never permission to retry.
`ErrUnknownMessage` belongs to the physical protocol owner. Other errors are
transport failures: stop without further output.

`Transport.Send` errors terminate output. Only message-size violations use
`*sqlstate.Error`, treated as statement errors in description, notice and
COPY-notice paths; other Send errors remain transport failures. Logical
diagnostics must not be confused with I/O errors.

Transport calls hold no engine mutex, but usually retain an operation lease.
Callbacks must not reenter Session or the engine; blocking Send/Flush must become
interruptible on session end. `Observer.Step` must not block or enter the engine
because admission may remain held. `Observer.SelectSQLError` must not join a live
reader, perform socket I/O or reenter Session; the physical owner may consult
EndRequested-gated native Check authority.

A panic in a command passes through `Dispatch` with its original value after the
statement was finished as failed and the operation released. No message is sent
for it. A transport owner that recovers it may go on: after an extended message
the session skips to Sync, otherwise it accepts the next command.

## Testing

```sh
make check RUN='^TestPGSession'
```

Use `RACE=1` for COPY and end-watcher tests. Follow the shared
[testing policy](../../docs/TESTING.md).
