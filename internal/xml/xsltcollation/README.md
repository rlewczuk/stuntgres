# internal/xml/xsltcollation

The en_US.utf8 LC_COLLATE ordering that libxslt's POSIX `xsl:sort` path uses.
`Compare(ctx, lang, caseOrder, a, b)` orders two sort keys for the XSLT runtime in
[`internal/xml`](../README.md); languages other than English compare byte-wise.
The comparator reads only the immutable constants of the generated `table.go`; it
opens no files, loads no locale and keeps no state between calls.

`table.go` is generated from the checked-in, hash-pinned inputs of this directory by
`python3 internal/xml/xsltcollation/generate.py`; see [PROVENANCE.md](PROVENANCE.md).
