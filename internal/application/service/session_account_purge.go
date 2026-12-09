package service

import (
	"context"

	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
)

// accountSessionPurger is what account deletion needs of the session
// service: the side state of a session that the normal session delete
// releases (chat-history knowledge with its chunks and vectors, the Redis
// web-search temporary KB, the bound sandbox, fork snapshots). The rows
// themselves are removed by AccountDeletionService in its transaction.
type accountSessionPurger interface {
	purgeSessionSideState(ctx context.Context, session *types.Session, knowledgeIDs []string)
}

var _ accountSessionPurger = (*sessionService)(nil)

// purgeSessionSideState mirrors the cleanup of DeleteSession for one
// session of a deleted account. ctx must carry the session's tenant (and
// the account as caller). Best effort: every failure is logged.
func (s *sessionService) purgeSessionSideState(ctx context.Context, session *types.Session, knowledgeIDs []string) {
	if s == nil || session == nil || session.ID == "" {
		return
	}
	if len(knowledgeIDs) > 0 && s.knowledgeService != nil {
		if err := deleteReferencedKnowledge(ctx, s.knowledgeService, "", knowledgeIDs); err != nil {
			logger.Warnf(ctx, "[AccountDelete] chat-history knowledge of session %s not deleted: %v", session.ID, err)
		}
	}
	if s.webSearchStateRepo != nil {
		if err := s.webSearchStateRepo.DeleteWebSearchTempKBState(ctx, session.ID); err != nil {
			logger.Warnf(ctx, "[AccountDelete] temporary KB of session %s not cleaned: %v", session.ID, err)
		}
	}
	s.destroyBoundSandbox(ctx, session.ID)
	s.releaseForkSnapshot(ctx, session)
}
