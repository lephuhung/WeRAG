package handler

import (
	"context"
	stderrors "errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	apperrors "github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/types"
)

func TestValidateTenantAPIKeyRequestRequiresCapabilitiesForScopedKey(t *testing.T) {
	err := validateTenantAPIKeyRequest(context.Background(), nil, 1, tenantAPIKeyCreateRequest{
		Name:       "integration",
		FullAccess: false,
	})
	if err == nil {
		t.Fatal("expected validation error for scoped key without capabilities")
	}
}

func TestValidateTenantAPIKeyRequestAllowsFullAccessWithoutCapabilities(t *testing.T) {
	if err := validateTenantAPIKeyRequest(context.Background(), nil, 1, tenantAPIKeyCreateRequest{
		Name:       "owner",
		FullAccess: true,
	}); err != nil {
		t.Fatalf("full-access key validation error = %v", err)
	}
}

func TestValidateTenantAPIKeyRequestAcceptsScopedKeyWithCapability(t *testing.T) {
	if err := validateTenantAPIKeyRequest(context.Background(), nil, 1, tenantAPIKeyCreateRequest{
		Name:         "chat",
		FullAccess:   false,
		Capabilities: []string{"chat"},
	}); err != nil {
		t.Fatalf("scoped key validation error = %v", err)
	}
}

// TestValidateTenantAPIKeyKnowledgeBaseOwnership kiểm tra ranh giới đơn vị của danh sách trắng kho tri thức.
// Đầu vào gồm ID kho tri thức cùng đơn vị, khác đơn vị và không tồn tại; chỉ ID cùng đơn vị được chấp nhận.
func TestValidateTenantAPIKeyKnowledgeBaseOwnership(t *testing.T) {
	lookup := func(_ context.Context, id string) (*types.KnowledgeBase, error) {
		switch id {
		case "kb-owned":
			return &types.KnowledgeBase{ID: id, TenantID: 42}, nil
		case "kb-other":
			return &types.KnowledgeBase{ID: id, TenantID: 43}, nil
		default:
			return nil, context.Canceled
		}
	}

	if err := validateTenantAPIKeyKnowledgeBaseIDsWithLookup(context.Background(), 42, []string{"kb-owned"}, lookup); err != nil {
		t.Fatalf("owned knowledge base validation error = %v", err)
	}
	if err := validateTenantAPIKeyKnowledgeBaseIDsWithLookup(context.Background(), 42, []string{"kb-other"}, lookup); err == nil {
		t.Fatal("expected cross-tenant knowledge base to be rejected")
	}
	if err := validateTenantAPIKeyKnowledgeBaseIDsWithLookup(context.Background(), 42, []string{"kb-missing"}, lookup); err == nil {
		t.Fatal("expected missing knowledge base to be rejected")
	}
}

// A platform-scope key acts in no organization without X-Tenant-ID, which a
// peer server never sends: the federation capability is refused at creation
// (alone or mixed) and the message points to the platform organization.
func TestCreatePlatformAPIKeyRefusesFederation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := &SystemHandler{} // refused before the key service is reached
	for _, body := range []string{
		`{"name":"province","capabilities":["federation"]}`,
		`{"name":"province","capabilities":["federation","system_runtime_read"]}`,
	} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/system/admin/api-keys", strings.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")
		h.CreatePlatformAPIKey(c)
		last := c.Errors.Last()
		if last == nil {
			t.Fatalf("%s: expected a validation error", body)
		}
		var appErr *apperrors.AppError
		if !stderrors.As(last.Err, &appErr) || appErr.HTTPCode != http.StatusBadRequest ||
			!strings.Contains(appErr.Message, "tổ chức nền tảng") {
			t.Fatalf("%s: error = %v", body, last.Err)
		}
	}
}
