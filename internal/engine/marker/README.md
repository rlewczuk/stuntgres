# internal/engine/marker

Encoding and decoding of marker envelopes: the versioned comment lines of a dump
script that carry state SQL cannot express (see *marker* in
[docs/GLOSSARY.md](../../../docs/GLOSSARY.md)). The package imports only the
standard library and holds no state. A package that owns a marker kind imports
it; `marker` itself knows no kind, version or record type.

## Contract

- `Line(kind, record)` renders one marker line: `-- <kind> <base64 of the
  record's JSON>` and a newline.
- `Payload(comment, familyPrefix, kind, fields)` recognizes a comment of one
  marker family and returns the decoded bytes. `matched` reports that the comment
  belongs to the family; `versionOK` that it names exactly `kind` and has the
  expected shape. A matched comment that is not `versionOK` is the caller's error
  to report, never a line to skip. Base64 is decoded strictly.
- `DecodeStrict(data, out)` unmarshals the JSON payload and rejects unknown
  fields and trailing data.

A marker grants nothing by itself: the owning package validates the decoded
record against real objects before Restore uses it.

## Testing

Pure units only:

```sh
go test -count=1 ./internal/engine/marker/
```
