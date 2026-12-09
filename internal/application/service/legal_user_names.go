package service

import (
	"context"
	"strings"

	"github.com/Tencent/WeKnora/internal/logger"
	"gorm.io/gorm"
)

// legalUserNames maps user ids to the names the SuperAdmin pages show
// beside a decision (who edited a draft, decided a request, reviewed a
// link): the username, else the email. Ids that are no user ("auto:matched",
// a deleted row) are left out, and the page falls back to the id. A deleted
// account still answers with its anonymised name. Errors are logged: a name
// is a convenience, never a reason to fail the list.
func legalUserNames(ctx context.Context, db *gorm.DB, ids ...string) map[string]string {
	out := map[string]string{}
	if db == nil {
		return out
	}
	seen := map[string]bool{}
	var keys []string
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] || strings.Contains(id, ":") {
			continue
		}
		seen[id] = true
		keys = append(keys, id)
	}
	if len(keys) == 0 {
		return out
	}
	var rows []struct {
		ID       string
		Username string
		Email    string
	}
	if err := db.WithContext(ctx).Table("users").Select("id, username, email").Where("id IN ?", keys).
		Scan(&rows).Error; err != nil {
		logger.Warnf(ctx, "[Legal] user names: %v", err)
		return out
	}
	for _, r := range rows {
		if name := strings.TrimSpace(r.Username); name != "" {
			out[r.ID] = name
		} else if email := strings.TrimSpace(r.Email); email != "" {
			out[r.ID] = email
		}
	}
	return out
}
