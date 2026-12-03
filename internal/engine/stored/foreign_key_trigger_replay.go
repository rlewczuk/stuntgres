package stored

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/marker"
)

const foreignKeyModeMarker = "stuntgres-fk-trigger-mode-v2"

// ForeignKeyModeReplay uses only stable logical names. Seal binds a complete
// native FK snapshot to the exact SQL bytes, never to allocated RI identities.
type ForeignKeyModeReplay struct {
	OwnerSchema string `json:"owner_schema"`
	OwnerTable  string `json:"owner_table"`
	Constraint  string `json:"constraint"`
	Slot        int    `json:"slot"`
	Mode        string `json:"mode"`
	Seal        string `json:"seal"`
	// Clones are addressed by their logical parent and physical target.
	// Replay can reorder LIST leaves and change which clone name gets assigned.
	CloneSchema string `json:"clone_schema,omitempty"`
	CloneTable  string `json:"clone_table,omitempty"`
	CloneName   string `json:"clone_name,omitempty"`
	// The root's first record names its exact provider, not an equivalent
	// unique index. Restore resolves this name to the newly imported OID.
	SupportSchema string `json:"support_schema,omitempty"`
	SupportIndex  string `json:"support_index,omitempty"`
}

type PositionedForeignKeyMode struct {
	Record     ForeignKeyModeReplay
	Start, End int
}

func (r ForeignKeyModeReplay) IsPartitionClone() bool { return r.CloneTable != "" }

func (r ForeignKeyModeReplay) Validate() error {
	if r.OwnerSchema == "" ||
		r.OwnerTable == "" ||
		r.Constraint == "" ||
		r.Slot < 0 ||
		r.Slot > 3 ||
		len(r.Mode) != 1 ||
		!catalog.TriggerMode(r.Mode[0]).Valid() ||
		len(r.Seal) != sha256.Size*2 {
		return fmt.Errorf("stuntgres: invalid foreign-key trigger mode record")
	}
	if r.CloneSchema != "" || r.CloneTable != "" || r.CloneName != "" {
		if r.CloneSchema == "" || r.CloneTable == "" || r.CloneName == "" {
			return fmt.Errorf("stuntgres: invalid foreign-key partition clone mode record")
		}
	}
	if r.SupportSchema != "" || r.SupportIndex != "" {
		if r.SupportSchema == "" || r.SupportIndex == "" || r.IsPartitionClone() || r.Slot != 0 {
			return fmt.Errorf("stuntgres: invalid foreign-key snapshot support")
		}
	}
	for _, c := range r.Seal {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return fmt.Errorf("stuntgres: invalid foreign-key snapshot seal")
		}
	}
	return nil
}

func (r ForeignKeyModeReplay) Comment() (string, error) {
	if err := r.Validate(); err != nil {
		return "", err
	}
	return marker.Line(foreignKeyModeMarker, r)
}

func DecodeForeignKeyMode(comment string) (ForeignKeyModeReplay, bool, error) {
	var r ForeignKeyModeReplay
	data, matched, versionOK, err := marker.Payload(comment, "stuntgres-fk-trigger-mode-", foreignKeyModeMarker, true)
	if !matched {
		return r, false, nil
	}
	bad := func() (ForeignKeyModeReplay, bool, error) {
		return ForeignKeyModeReplay{}, true, fmt.Errorf("stuntgres: invalid foreign-key trigger mode annotation")
	}
	if !versionOK || err != nil {
		return bad()
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	token, err := decoder.Token()
	if err != nil || token != json.Delim('{') {
		return bad()
	}
	seen := make(map[string]bool)
	for decoder.More() {
		token, err := decoder.Token()
		name, ok := token.(string)
		if err != nil || !ok || seen[name] {
			return bad()
		}
		seen[name] = true
		var target any
		switch name {
		case "owner_schema":
			target = &r.OwnerSchema
		case "owner_table":
			target = &r.OwnerTable
		case "constraint":
			target = &r.Constraint
		case "slot":
			var raw json.RawMessage
			if decoder.Decode(&raw) != nil || bytes.Equal(raw, []byte("null")) || json.Unmarshal(raw, &r.Slot) != nil {
				return bad()
			}
			continue
		case "mode":
			target = &r.Mode
		case "seal":
			target = &r.Seal
		case "clone_schema":
			target = &r.CloneSchema
		case "clone_table":
			target = &r.CloneTable
		case "clone_name":
			target = &r.CloneName
		case "support_schema":
			target = &r.SupportSchema
		case "support_index":
			target = &r.SupportIndex
		default:
			return bad()
		}
		if decoder.Decode(target) != nil {
			return bad()
		}
	}
	if token, err = decoder.Token(); err != nil || token != json.Delim('}') {
		return bad()
	}
	if _, err = decoder.Token(); err != io.EOF {
		return bad()
	}
	for _, field := range [...]string{"owner_schema", "owner_table", "constraint", "slot", "mode", "seal"} {
		if !seen[field] {
			return bad()
		}
	}
	if (seen["clone_schema"] || seen["clone_table"] || seen["clone_name"]) &&
		!(r.IsPartitionClone() && seen["clone_schema"] && seen["clone_table"] && seen["clone_name"]) {
		return bad()
	}
	if seen["support_schema"] != seen["support_index"] || seen["support_index"] && (r.SupportSchema == "" || r.SupportIndex == "") {
		return bad()
	}
	if r.Validate() != nil {
		return bad()
	}
	return r, true, nil
}

// ValidateForeignKeyModeFooter removes only complete native record lines from
// the seal calculation. SQL appended after the footer remains ordinary SQL:
// it invalidates the waiver, rather than replacing its normal FK diagnostic.
func ValidateForeignKeyModeFooter(script string, records []PositionedForeignKeyMode) (bool, error) {
	if len(records) == 0 {
		return false, nil
	}
	digest := sha256.New()
	var buffer [4096]byte
	writeSQL := func(text string) {
		for len(text) != 0 {
			n := copy(buffer[:], text)
			_, _ = digest.Write(buffer[:n])
			text = text[n:]
		}
	}
	cursor := 0
	seal := records[0].Record.Seal
	masks := make(map[[5]string]uint8)
	for _, entry := range records {
		r := entry.Record
		if err := r.Validate(); err != nil {
			return false, err
		}
		if r.Seal != seal {
			return false, fmt.Errorf("stuntgres: inconsistent foreign-key snapshot seals")
		}
		if entry.Start < cursor ||
			entry.End < entry.Start ||
			entry.End > len(script) ||
			entry.Start > 0 && script[entry.Start-1] != '\n' ||
			!strings.HasPrefix(script[entry.Start:entry.End], "-- "+foreignKeyModeMarker+" ") {
			return false, fmt.Errorf("stuntgres: invalid foreign-key snapshot footer position")
		}
		key := [5]string{r.OwnerSchema, r.OwnerTable, r.Constraint, r.CloneSchema, r.CloneTable}
		bit := uint8(1) << r.Slot
		if masks[key]&bit != 0 {
			return false, fmt.Errorf("stuntgres: duplicate foreign-key snapshot slot")
		}
		masks[key] |= bit
		writeSQL(script[cursor:entry.Start])
		cursor = entry.End
		if cursor < len(script) && script[cursor] == '\n' {
			cursor++
		}
	}
	for key, mask := range masks {
		if key[3] != "" && mask != 3 && mask != 12 || key[3] == "" && mask != 15 {
			return false, fmt.Errorf("stuntgres: incomplete foreign-key mode snapshot")
		}
	}
	writeSQL(script[cursor:])
	return hex.EncodeToString(digest.Sum(nil)) == seal, nil
}
