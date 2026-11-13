package parser

// CreateOperatorClass retains declaration order, including STORAGE, for utility admission.
type CreateOperatorClass struct {
	Name      ObjectName
	Default   bool
	InputType TypeName
	Method    Identifier
	Family    ObjectName
	Items     []OperatorFamilyItem
	Pos       Position
}

func (*CreateOperatorClass) statement() {}

type AlterOperatorClassAction string

const (
	AlterOperatorClassActionRename AlterOperatorClassAction = "rename"
	AlterOperatorClassActionOwner  AlterOperatorClassAction = "owner"
	AlterOperatorClassActionSchema AlterOperatorClassAction = "schema"
)

type AlterOperatorClass struct {
	Name          ObjectName
	Method        Identifier
	Action        AlterOperatorClassAction
	Target        Identifier
	OwnerIdentity bool
	Pos           Position
}

func (*AlterOperatorClass) statement() {}

type DropOperatorClass struct {
	Name     ObjectName
	Method   Identifier
	IfExists bool
	Mode     DropMode
	Pos      Position
}

func (*DropOperatorClass) statement() {}
