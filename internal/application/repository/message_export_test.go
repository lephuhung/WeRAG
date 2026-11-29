package repository

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Tencent/WeKnora/internal/types"
)

// The export read pages user and assistant rows in chat order and leaves
// the heavy columns (agent steps, images) unread.
func TestListSessionMessagesForExport(t *testing.T) {
	repo, db := newMessageRepositoryForForkTest(t)
	at := time.Date(2026, 10, 16, 7, 0, 0, 0, time.UTC)
	seedMessage(t, db, "m1", "s1", "user", at)
	seedMessage(t, db, "m2", "s1", "assistant", at.Add(time.Second))
	seedMessage(t, db, "m3", "s1", "system", at.Add(2*time.Second))
	seedMessage(t, db, "m4", "s1", "user", at.Add(3*time.Second))
	seedMessage(t, db, "x1", "s2", "user", at)
	require.NoError(t, db.Model(&types.Message{}).Where("id = ?", "m2").Updates(map[string]any{
		"content": "Trả lời", "agent_steps": `[{"iteration":1,"thought":"nặng"}]`, "agent_id": "a1",
	}).Error)

	ctx := context.Background()
	page, err := repo.ListSessionMessagesForExport(ctx, "s1", 0, 2)
	require.NoError(t, err)
	require.Len(t, page, 2)
	require.Equal(t, []string{"m1", "m2"}, []string{page[0].ID, page[1].ID})
	require.Equal(t, "Trả lời", page[1].Content)
	require.Equal(t, "a1", page[1].AgentID)
	require.Empty(t, page[1].AgentSteps, "agent steps are not read")

	rest, err := repo.ListSessionMessagesForExport(ctx, "s1", 2, 10)
	require.NoError(t, err)
	require.Len(t, rest, 1, "the system row is not exported")
	require.Equal(t, "m4", rest[0].ID)
}
