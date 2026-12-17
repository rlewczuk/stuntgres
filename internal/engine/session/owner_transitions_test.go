package session

import (
	"strings"
	"testing"

	"stuntgres/internal/sqlstate"
)

func TestOwnerChainModes(t *testing.T) {
	owner := &TransactionOwner{
		TransactionModes: TransactionModes{Isolation: Serializable, ReadOnly: true, Deferrable: true},
		ownerIdentity:    ownerIdentity{State: TxActive},
		ownerSavepoints:  ownerSavepoints{Savepoints: []SavepointMark{{TransactionModes: TransactionModes{ReadOnly: false}}, {TransactionModes: TransactionModes{ReadOnly: true}}}},
	}
	if modes := owner.ChainModes(true); modes != (TxOptions{Isolation: Serializable, ReadOnly: true, Deferrable: true}) {
		t.Fatal("healthy commit carries the current child mode", modes)
	}
	if modes := owner.ChainModes(false); modes.ReadOnly || modes.Isolation != Serializable || !modes.Deferrable {
		t.Fatal("rollback takes the outermost access mode", modes)
	}
	owner.State = TxAborted
	if modes := owner.ChainModes(true); modes.ReadOnly {
		t.Fatal("failed commit takes the outermost access mode", modes)
	}
	owner.Savepoints = nil
	if modes := owner.ChainModes(false); !modes.ReadOnly {
		t.Fatal("without savepoints rollback keeps the block mode", modes)
	}
}

func TestOwnerPrepareRefusalOrder(t *testing.T) {
	long := strings.Repeat("x", 200)
	owner := &TransactionOwner{ownerSnapshot: ownerSnapshot{AccessedTemporary: true}, TransactionEffects: TransactionEffects{CommitEffects: CommitEffects{NotificationEvents: []Notification{{}}}}}
	for _, tc := range []struct {
		gid             string
		hold            bool
		foreign         ForeignParticipation
		code, substring string
	}{
		{long, true, PostgresFDWParticipation, "0A000", "WITH HOLD"},
		{long, false, GenericForeignParticipation, "22023", "too long"},
		{long, false, PostgresFDWParticipation, "0A000", "postgres_fdw foreign tables"},
		{"g", false, GenericForeignParticipation, "0A000", "temporary objects"},
		{"g", false, PostgresFDWParticipation, "0A000", "postgres_fdw foreign tables"},
	} {
		err := owner.PrepareRefusal(tc.gid, tc.hold, tc.foreign)
		if preparedRegistryCode(err) != tc.code || !strings.Contains(err.Error(), tc.substring) {
			t.Fatal(tc.substring, err)
		}
	}
	owner.AccessedTemporary = false
	owner.ExportedSnapshots = true
	if err := owner.PrepareRefusal("g", false, GenericForeignParticipation); preparedRegistryCode(err) != "0A000" ||
		!strings.Contains(err.Error(), "exported snapshots") {
		t.Fatal("exported snapshots", err)
	}
	if err := owner.PrepareRefusal("g", false, PostgresFDWParticipation); preparedRegistryCode(err) != "0A000" ||
		!strings.Contains(err.Error(), "postgres_fdw foreign tables") {
		t.Fatal("stock refusal after export", err)
	}
	owner.ExportedSnapshots = false
	for _, tc := range []struct {
		foreign ForeignParticipation
		message string
	}{
		{GenericForeignParticipation, "cannot PREPARE a transaction that has operated on foreign tables"},
		{PostgresFDWParticipation, "cannot PREPARE a transaction that has operated on postgres_fdw foreign tables"},
	} {
		detail, ok := owner.PrepareRefusal("g", false, tc.foreign).(*sqlstate.Error)
		if !ok || detail.Code != "0A000" || detail.Message != tc.message {
			t.Fatal(tc.message, detail)
		}
	}
	if err := owner.PrepareRefusal("g", false, NoForeignParticipation); !strings.Contains(err.Error(), "LISTEN") {
		t.Fatal("notifications", err)
	}
	owner.NotificationEvents = nil
	if err := owner.PrepareRefusal("g", false, NoForeignParticipation); err != nil {
		t.Fatal("eligible", err)
	}
}
