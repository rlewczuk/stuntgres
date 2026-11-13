package parser

type DictionaryOption struct {
	CollationOption
	Supplied bool
}
type CreateDictionary struct {
	Name    ObjectName
	Options []DictionaryOption
	Pos     Position
}

type AlterDictionaryAction string

const (
	AlterDictionaryActionOptions AlterDictionaryAction = "options"
	AlterDictionaryActionRename  AlterDictionaryAction = "rename"
	AlterDictionaryActionSchema  AlterDictionaryAction = "schema"
	AlterDictionaryActionOwner   AlterDictionaryAction = "owner"
)

type AlterDictionary struct {
	Name          ObjectName
	Options       []DictionaryOption
	Action        AlterDictionaryAction
	Target        Identifier
	OwnerIdentity bool
	Pos           Position
}
type DropDictionary struct {
	Names    []ObjectName
	IfExists bool
	Mode     DropMode
	Pos      Position
}

func (*CreateDictionary) statement() {}
func (*AlterDictionary) statement()  {}
func (*DropDictionary) statement()   {}
