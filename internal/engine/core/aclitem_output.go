package core

import (
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/regobj"
	"stuntgres/internal/sqltype"
)

func (s *StatementScope) FormatACLRole(authority *sqltype.ACLAuthority, id uint32) (string, error) {
	if s == nil || s.Inquiry.CommentCatalog.CatalogOwner() == nil {
		return exec.DetachedPresentation{}.FormatACLRole(authority, id)
	}
	return (regobj.ACLItemOutput{CatalogOwner: s.Inquiry.CommentCatalog.CatalogOwner(), Roles: s.Inquiry.commentRoles}).FormatACLRole(authority, id)
}
