# internal/sqltype/isnranges

Hyphenation range tables of the ISN types (EAN13, ISBN, ISMN, ISSN), copied from
PostgreSQL REL_18_6 `contrib/isn`. Data only: a `Range` is one pair of hyphenated
prefixes (`Low`, `High`), and each table keeps the upstream order. The package
imports nothing and declares no function; `internal/sqltype` owns ISN parsing,
validation and output. The tables are never modified at run time.
