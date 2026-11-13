package parser

// Encoding operands retain Sconst bytes; they are not NAME-clipped identifiers.
type CreateConversion struct {
	Name                ObjectName
	Source, Destination string
	Function            ObjectName
	Default             bool
	Pos                 Position
}

func (*CreateConversion) statement() {}

type AlterConversionAction string

const (
	AlterConversionActionRename AlterConversionAction = "rename"
	AlterConversionActionSchema AlterConversionAction = "schema"
	AlterConversionActionOwner  AlterConversionAction = "owner"
)

type AlterConversion struct {
	Name          ObjectName
	Action        AlterConversionAction
	Target        Identifier
	OwnerIdentity bool
	Pos           Position
}

func (*AlterConversion) statement() {}

type DropConversion struct {
	Names    []ObjectName
	IfExists bool
	Mode     DropMode
	Pos      Position
}

func (*DropConversion) statement() {}
