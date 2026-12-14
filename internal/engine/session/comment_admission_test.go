package session

import (
	"testing"

	"stuntgres/internal/parser"
)

func TestCommentExplicitUtilityAdmission(t *testing.T) {
	for _, kind := range []parser.CommentKind{parser.CommentTable, parser.CommentView, parser.CommentMaterializedView, parser.CommentColumn, parser.CommentForeignTable, parser.CommentSchema, parser.CommentRole, parser.CommentSequence, parser.CommentExtension, parser.CommentTextSearchDictionary, parser.CommentType, parser.CommentDomain, parser.CommentIndex, parser.CommentTrigger, parser.CommentConstraint, parser.CommentFunction, parser.CommentProcedure, parser.CommentRoutine} {
		if StatementTraits(&parser.Comment{Kind: kind}).ExplicitUtility {
			t.Errorf("shipped comment kind %d remains excluded", kind)
		}
	}
	for _, stmt := range []parser.Statement{&parser.Comment{}, &parser.Comment{Kind: parser.CommentKind(255)}, &parser.CreateRole{}, &parser.CreateIndex{}, &parser.CreateView{}} {
		if !StatementTraits(stmt).ExplicitUtility {
			t.Errorf("unrelated/unknown utility %T was blanket admitted", stmt)
		}
	}
}
