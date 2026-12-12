package extension

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
)

func encodeV3Record(t *testing.T, record OwnerRecord) string {
	t.Helper()
	data, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	return OwnersMarker + " " + base64.StdEncoding.EncodeToString(data)
}

func TestExtensionOwnerV3RepresentedIdentities(t *testing.T) {
	record := OwnerRecord{Name: "unaccent", Schema: "target", Version: "1.1", Owner: "postgres", Present: true, Members: make([]MemberOwner, 0)}
	kinds := []string{"procedure", "type", "relation", "operator", "operator_class", "operator_family", "parser", "template", "dictionary", "configuration", "collation", "conversion", "schema", "language", "access_method", "event_trigger", "foreign_wrapper", "foreign_server", "cast"}
	for _, kind := range kinds {
		member := MemberOwner{Kind: kind, Schema: "objects", Name: "object_" + kind, Extension: "unaccent"}
		switch kind {
		case "schema", "language", "access_method", "event_trigger", "foreign_wrapper", "foreign_server", "cast":
			member.Schema = ""
		}
		switch kind {
		case "procedure":
			member.Signature = "integer, pg_catalog.text"
		case "operator":
			member.Signature = "integer, integer"
		case "operator_class", "operator_family":
			member.Signature = "btree"
		case "cast":
			member.Name = "integer"
			member.Signature = "pg_catalog.text"
		}
		record.Members = append(record.Members, member)
	}
	decoded, found, err := DecodeOwners(encodeV3Record(t, record))
	if err != nil || !found || len(decoded.Members) != len(kinds) {
		t.Fatal(decoded, found, err)
	}
	for i, member := range decoded.Members {
		if member.Declaration != nil || member.Owner != "" || member.Version != "" || member.ACL != nil || member.Kind != kinds[i] {
			t.Fatal("ordinary member acquired installed authority", member)
		}
	}
	for _, version := range []string{"v1", "v2", "v4"} {
		text := strings.Replace(encodeV3Record(t, record), "owners-v3", "owners-"+version, 1)
		if _, found, err := DecodeOwners(text); !found || err == nil {
			t.Fatal("non-v3 codec accepted", text, found, err)
		}
	}
	record.Members[0].Owner = "postgres"
	if _, _, err := DecodeOwners(encodeV3Record(t, record)); err == nil {
		t.Fatal("ordinary serializer owner was duplicated in installation authority")
	}
}

func TestExtensionOwnerV3ReleaseDeclarations(t *testing.T) {
	zero := 0
	record := OwnerRecord{Name: "fuzzystrmatch", Schema: "public", Version: "1.2", Owner: "postgres", Present: true, Members: []MemberOwner{
		{Declaration: &zero, Version: "1.1", Kind: "procedure", Schema: "public", Name: "older", Signature: "pg_catalog.text, pg_catalog.text", Extension: "fuzzystrmatch", Owner: "postgres"},
		{Declaration: &zero, Version: "1.2", Kind: "procedure", Schema: "elsewhere", Name: "newer", Signature: "pg_catalog.text", Extension: "", Owner: "postgres"},
	}}
	if _, found, err := DecodeOwners(encodeV3Record(t, record)); !found || err != nil {
		t.Fatal("distinct release declarations conflated", found, err)
	}
	record.Members[1].Version = "1.1"
	if _, _, err := DecodeOwners(encodeV3Record(t, record)); err == nil {
		t.Fatal("duplicate immutable release declaration accepted")
	}
}

func TestExtensionOwnerV3DeclarationCount(t *testing.T) {
	for _, tt := range []struct {
		name, provider, version, countFields string
		want                                 int
	}{
		{"current", "cube", "1.5", `,"declarations":56`, 56},
		{"predecessor", "cube", "1.5", "", 0},
		{"other uncounted provider", "unaccent", "1.1", "", 0},
		{"null", "cube", "1.5", `,"declarations":null`, -1},
		{"duplicate", "cube", "1.5", `,"declarations":56,"declarations":56`, -1},
		{"zero", "cube", "1.5", `,"declarations":0`, -1},
		{"negative", "cube", "1.5", `,"declarations":-56`, -1},
		{"old recipe count", "cube", "1.5", `,"declarations":48`, -1},
		{"wrong count", "cube", "1.5", `,"declarations":57`, -1},
		{"noninteger", "cube", "1.5", `,"declarations":56.0`, -1},
		{"string", "cube", "1.5", `,"declarations":"56"`, -1},
		{"wrong provider", "unaccent", "1.5", `,"declarations":56`, -1},
		{"wrong version", "cube", "1.4", `,"declarations":56`, -1},
		{"ltree current", "ltree", "1.3", `,"declarations":117`, 117},
		{"ltree predecessor", "ltree", "1.3", "", 0},
		{"ltree null", "ltree", "1.3", `,"declarations":null`, -1},
		{"ltree duplicate", "ltree", "1.3", `,"declarations":117,"declarations":117`, -1},
		{"ltree zero", "ltree", "1.3", `,"declarations":0`, -1},
		{"ltree old recipe count", "ltree", "1.3", `,"declarations":94`, -1},
		{"ltree scalar-only count", "ltree", "1.3", `,"declarations":108`, -1},
		{"ltree wrong count", "ltree", "1.3", `,"declarations":118`, -1},
		{"ltree wrong provider", "cube", "1.5", `,"declarations":117`, -1},
		{"ltree wrong version", "ltree", "1.2", `,"declarations":117`, -1},
		{"ltree noninteger", "ltree", "1.3", `,"declarations":117.0`, -1},
		{"ltree string", "ltree", "1.3", `,"declarations":"117"`, -1},
		{"intarray current", "intarray", "1.5", `,"declarations":73`, 73},
		{"intarray current reused family", "intarray", "1.5", `,"declarations":72`, 72},
		{"intarray predecessor", "intarray", "1.5", "", 0},
		{"intarray explicit zero", "intarray", "1.5", `,"declarations":0`, -1},
		{"intarray explicit predecessor", "intarray", "1.5", `,"declarations":49`, -1},
		{"intarray unknown count", "intarray", "1.5", `,"declarations":74`, -1},
		{"intarray wrong version", "intarray", "1.4", `,"declarations":73`, -1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			data := `{"name":"` + tt.provider + `","version":"` + tt.version +
				`","schema":"target","owner":"postgres","present":true,"members":[]` + tt.countFields + `}`
			comment := OwnersMarker + " " + base64.StdEncoding.EncodeToString([]byte(data))
			record, found, err := DecodeOwners(comment)
			if tt.want < 0 {
				if !found || err == nil || err.Error() != "stuntgres: invalid extension owner metadata" {
					t.Fatalf("expected recognized malformed metadata, got found=%t, err=%v", found, err)
				}
				return
			}
			if !found || err != nil || record.Declarations != tt.want {
				t.Fatalf("expected declaration count %d, got %d, found=%t, err=%v", tt.want, record.Declarations, found, err)
			}
		})
	}
}

func TestExtensionOwnerImportLateFailureAtomic(t *testing.T) {
	view, ext := identityFixture("1.2")
	root := authorization.Seed(view.CatalogOwner().Principals)
	recipient := view.CatalogOwner().Principals.Principal(99)
	root, err := root.PutDescriptor(authorization.RoleDescriptor{Ref: recipient, Name: "recipient"})
	if err != nil {
		t.Fatal(err)
	}
	roles := root.Read(ext.Owner)
	text, err := OwnerMetadata(view, roles, ext)
	if err != nil {
		t.Fatal(err)
	}
	record, found, err := DecodeOwners(strings.TrimSpace(strings.TrimPrefix(text, "-- ")))
	if !found || err != nil {
		t.Fatal(found, err)
	}
	record.Members[0].Owner = "recipient"
	record.Members[len(record.Members)-1].Owner = "missing_owner"
	candidate := catalog.CloneState(view.State())
	if changed, err := ImportOwners(context.Background(), view.WithState(candidate), roles, []OwnerRecord{record}); changed || err == nil {
		t.Fatal("late missing role accepted", changed, err)
	}
	for address, descriptor := range view.Descriptors() {
		if candidate.Get(address) != descriptor {
			t.Fatal("failed import changed private candidate", address)
		}
	}
}

func TestExtensionOwnerReplayValidationPhase(t *testing.T) {
	view, ext := identityFixture("1.2")
	root := authorization.Seed(view.CatalogOwner().Principals)
	roles := root.Read(ext.Owner)
	text, err := OwnerMetadata(view, roles, ext)
	if err != nil {
		t.Fatal(err)
	}
	record, found, err := DecodeOwners(strings.TrimSpace(strings.TrimPrefix(text, "-- ")))
	if !found || err != nil {
		t.Fatal(found, err)
	}
	stage := catalog.CloneState(view.State())
	detached := *ext
	detached.Members = nil
	stage.SetDescriptor(ext.Address(), &detached)
	for _, address := range ext.Members {
		current := stage.Get(address)
		next, err := catalog.WithExtensionMembership(current, ids.ObjectAddress{}, current.Revision())
		if err != nil {
			t.Fatal(err)
		}
		stage.SetDescriptor(address, next)
	}
	current := view.WithState(stage)
	record.Members = append(record.Members, MemberOwner{Kind: "procedure", Schema: "public", Name: "ordinary_later", Signature: "pg_catalog.text", Extension: ext.Name()})
	snapshot := catalog.CloneState(stage)
	if err := ValidateOwnerReplay(context.Background(), current, roles, []OwnerRecord{record}); err != nil {
		t.Fatal("authority phase required final membership or future ordinary CREATE", err)
	}
	for _, change := range []string{"version", "identity", "signature", "missing"} {
		t.Run(change, func(t *testing.T) {
			bad := record
			bad.Members = append([]MemberOwner(nil), record.Members...)
			switch change {
			case "version":
				bad.Version = "0.0"
			case "identity":
				bad.Members[0].Name = "missing_installed"
			case "signature":
				bad.Members[0].Signature = "pg_catalog.oid"
			case "missing":
				bad.Members = bad.Members[1:]
			}
			err := ValidateOwnerReplay(context.Background(), current, roles, []OwnerRecord{bad})
			var sql interface{ SQLState() string }
			if err == nil || err.Error() != "stuntgres: invalid extension owner metadata" || errors.As(err, &sql) {
				t.Fatal("malformed authority did not return ordinary codec rejection", err)
			}
		})
	}
	if _, err := ImportOwners(context.Background(), current, roles, []OwnerRecord{record}); err == nil {
		t.Fatal("final import skipped current membership or ordinary target validation")
	}
	for address, original := range snapshot.Descriptors() {
		if stage.Get(address) != original {
			t.Fatal("validation-only pass changed a private descriptor", address)
		}
	}
}
