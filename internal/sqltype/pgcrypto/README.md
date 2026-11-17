# internal/sqltype/pgcrypto

The pgcrypto extension family: `digest`/`hmac`, password hashing (`crypt`,
`gen_salt`), raw ciphers, armor and PGP symmetric encryption, with the
evaluation plans that bind them to SQL signatures (`BindPgcrypto`, `PgcryptoPlan`).

## Layering

Imports the standard library, `sqlstate`, `util`, `workadmission` and
`internal/sqltype`. `sqltype` never imports this package. Values enter and leave
through the exported `sqltype` constructors and accessors only. Catalog
registration and the entropy source belong to the engine (`functions`,
`extension`); kernels take entropy as an argument.

Password hashing honors cancellation and, in activated contexts only,
`workadmission` (`WorkPasswordBcrypt`, `WorkPasswordSHA`).

## Testing

Units call kernels and plans directly: `RUN='^TestPgcrypto'`. Public SQL behavior
is covered in `reference/extensions`. Follow [docs/TESTING.md](../../../docs/TESTING.md).
