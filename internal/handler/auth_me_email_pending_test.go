package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Tencent/WeKnora/internal/application/service"
	"github.com/Tencent/WeKnora/internal/config"
	"github.com/Tencent/WeKnora/internal/types"
)

// GET /auth/me says when the next password sign-in would be refused for
// an unconfirmed address (the app shell's reminder), and only then.
func TestAuthMeEmailVerificationPending(t *testing.T) {
	gin.SetMode(gin.TestMode)
	now := time.Now()
	cases := []struct {
		name      string
		verified  *time.Time
		settingOn bool
		noService bool
		want      bool
	}{
		{"unconfirmed, switch on", nil, true, false, true},
		{"confirmed", &now, true, false, false},
		{"unconfirmed, switch off", nil, false, false, false},
		{"no account email service", nil, true, true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			settings := &emailTestSettings{values: map[string]any{
				service.EmailVerificationRequiredSettingKey: tc.settingOn,
			}}
			h := &AuthHandler{
				userService: &membershipStateUserService{
					tenantPolicyUserService: tenantPolicyUserService{user: &types.User{ID: "u1", EmailVerifiedAt: tc.verified}},
				},
				configInfo:       &config.Config{Tenant: &config.TenantConfig{}},
				systemSettingSvc: &tenantPolicySettingService{enabled: false},
			}
			if !tc.noService {
				h.accountEmail = service.NewAccountEmailService(nil, nil, nil, settings, nil)
			}
			r := gin.New()
			r.GET("/auth/me", h.GetCurrentUser)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/auth/me", nil))
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			var body struct {
				Data struct {
					Pending bool `json:"email_verification_pending"`
				} `json:"data"`
			}
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
			require.Equal(t, tc.want, body.Data.Pending)
		})
	}
}
