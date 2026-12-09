package repository

import (
	"context"
	"testing"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// Deleting knowledge drops its legal_document_links rows, and only those
// of the tenant's own deleted rows: an approved link left on a deleted copy
// is reported by the legal data check once its document gets a new copy.
func TestDeleteKnowledgeList_DropsLegalLinks(t *testing.T) {
	db := setupKnowledgeTestDB(t)
	repo := NewKnowledgeRepository(db).(*knowledgeRepository)
	ctx := context.Background()
	kbID := uuid.New().String()
	gone := insertKnowledgeInKB(t, db, 1, kbID, types.ParseStatusCompleted)
	kept := insertKnowledgeInKB(t, db, 1, kbID, types.ParseStatusCompleted)
	otherTenant := insertKnowledgeInKB(t, db, 2, kbID, types.ParseStatusCompleted)
	for _, id := range []string{gone, kept, otherTenant} {
		require.NoError(t, db.Create(&types.LegalDocumentLink{KnowledgeID: id, KnowledgeBaseID: kbID,
			LegalDocumentID: "doc-1", ReviewStatus: types.LegalReviewApproved}).Error)
	}

	// another tenant's id in the list deletes neither its row nor its link
	require.NoError(t, repo.DeleteKnowledgeList(ctx, 1, []string{gone, otherTenant}))
	var left []string
	require.NoError(t, db.Model(&types.LegalDocumentLink{}).Order("knowledge_id").Pluck("knowledge_id", &left).Error)
	want := []string{kept, otherTenant}
	if want[0] > want[1] {
		want[0], want[1] = want[1], want[0]
	}
	require.Equal(t, want, left)
	rows, err := repo.GetKnowledgeBatch(ctx, 2, []string{otherTenant})
	require.NoError(t, err)
	require.Len(t, rows, 1)

	require.NoError(t, repo.DeleteKnowledgeList(ctx, 1, nil))
}
