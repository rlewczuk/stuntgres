# pgsession

Package pgsession is the transport-neutral PostgreSQL protocol session over one engine session, used by pgserver and libspq. See the [session design](../../docs/design/LIBSPQ-PGSESSION.md).

## Testing

```sh
make check RUN='^TestPGSession'
```
