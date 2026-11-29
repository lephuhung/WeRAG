package handler

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/application/repository"
	"github.com/Tencent/WeKnora/internal/application/service"
	"github.com/Tencent/WeKnora/internal/config"
	"github.com/Tencent/WeKnora/internal/types"
)

// verifyRecordingUserService remembers the RegisterRequest it got.
type verifyRecordingUserService struct {
	invitedRegistrationUserService
	req *types.RegisterRequest
}

func (s *verifyRecordingUserService) Register(ctx context.Context, req *types.RegisterRequest) (*types.User, error) {
	s.req = req
	return s.invitedRegistrationUserService.Register(ctx, req)
}

// A share link is bound to no address, so an account made from it is not
// taken as verified: it gets the activation mail like a self-serve sign-up,
// and still signs in at once. Without working mail it is created verified.
func TestRegisterByInviteSendsActivationMail(t *testing.T) {
	for _, mailReady := range []bool{true, false} {
		name := "mail ready"
		if !mailReady {
			name = "no mail"
		}
		t.Run(name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
			require.NoError(t, err)
			require.NoError(t, db.AutoMigrate(&types.Tenant{}, &types.User{}, &types.UserEmailToken{}, &types.AuthToken{}))
			settings := &emailTestSettings{values: map[string]any{
				types.SMTPEnabledSettingKey:     mailReady,
				types.SMTPHostSettingKey:        "smtp.example.com",
				types.SMTPFromAddressSettingKey: "no-reply@example.com",
			}}
			userRepo := repository.NewUserRepository(db)
			notifier := service.NewEmailNotifier(&config.Config{FrontendBaseURL: "https://ai.example.vn"}, settings, userRepo, nil, nil, nil, nil)
			sender := &recordingSender{}
			notifier.SetSenderForTest(sender)
			notifier.SetAsyncForTest(func(fn func()) { fn() })
			accountEmail := service.NewAccountEmailService(userRepo, repository.NewUserEmailTokenRepository(db), repository.NewAuthTokenRepository(db), settings, notifier)

			users := &verifyRecordingUserService{}
			h := &AuthHandler{
				userService:   users,
				tenantService: &invitedRegistrationTenantService{},
				invitationSvc: &invitedRegistrationInvitationService{},
				accountEmail:  accountEmail,
			}
			r := gin.New()
			r.Use(errorCapture())
			r.POST("/auth/register-by-invite", h.RegisterByInvite)
			body := []byte(`{"token":"invite-token","email":"alice@example.com","username":"alice","password":"supersecret1","accept_terms":true}`)
			req := httptest.NewRequest(http.MethodPost, "/auth/register-by-invite", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)

			require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
			require.Contains(t, w.Body.String(), `"token":"access"`, "the account still signs in at once")
			require.NotNil(t, users.req)
			require.Equal(t, !mailReady, users.req.EmailVerified)
			require.NotContains(t, w.Body.String(), "email_verification_required",
				"the page must not mistake the signed-in answer for a refused sign-in")
			if mailReady {
				require.Contains(t, w.Body.String(), `"activation_mail_sent":true`, "the page tells the person to open the mail")
				require.Len(t, sender.sent, 1)
				require.Contains(t, sender.sent[0].Text, "/verify-email?token=")
			} else {
				require.NotContains(t, w.Body.String(), "activation_mail_sent")
				require.Empty(t, sender.sent)
			}
		})
	}
}
