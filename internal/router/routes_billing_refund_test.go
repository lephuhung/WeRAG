package router

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/Tencent/WeKnora/internal/config"
	"github.com/Tencent/WeKnora/internal/handler"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/middleware"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// refundStub records the actor each call reached the service with.
type refundStub struct {
	interfaces.UsageRefundService
	calls []string
}

func (s *refundStub) rec(name string, a types.UsageRefundActor) {
	who := a.UserID
	if a.SuperAdmin {
		who += "+super"
	}
	if a.TenantAdmin {
		who += "+tenantadmin"
	}
	s.calls = append(s.calls, name+" "+who)
}

func (s *refundStub) Approve(_ context.Context, a types.UsageRefundActor, id string) (*types.UsageRefundView, error) {
	s.rec("approve "+id, a)
	return &types.UsageRefundView{UsageRefund: &types.UsageRefund{ID: id}}, nil
}

func (s *refundStub) MarkPaid(_ context.Context, a types.UsageRefundActor, id string, _ types.UsageRefundPayment) (*types.UsageRefundView, error) {
	s.rec("paid "+id, a)
	return &types.UsageRefundView{UsageRefund: &types.UsageRefund{ID: id}}, nil
}

func (s *refundStub) List(_ context.Context, a types.UsageRefundActor, _ types.UsageRefundFilter) ([]*types.UsageRefundView, error) {
	s.rec("list", a)
	return nil, nil
}

func (s *refundStub) RequestByCode(_ context.Context, a types.UsageRefundActor, code string, _ types.UsageRefundRequest) (*types.UsageRefundView, error) {
	s.rec("request "+code, a)
	return &types.UsageRefundView{UsageRefund: &types.UsageRefund{ID: "r1"}}, nil
}

func (s *refundStub) ListForScope(_ context.Context, a types.UsageRefundActor, scopeType, scopeID string) ([]*types.UsageRefundView, error) {
	s.rec("mine "+scopeType+":"+scopeID, a)
	return nil, nil
}

func serveRefundRoute(t *testing.T, stub *refundStub, who billingCaller, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(middleware.ErrorHandler())
	RegisterRefundRoutes(engine.Group("/api/v1"), handler.NewUsageRefundHandler(stub), &rbacGuards{cfg: &config.Config{}})
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	ctx := context.WithValue(req.Context(), types.TenantIDContextKey, uint64(10003))
	ctx = context.WithValue(ctx, types.UserIDContextKey, who.user)
	ctx = types.WithCaller(ctx, types.Caller{TenantID: 10003, UserID: who.user, Role: who.role})
	if who.super {
		ctx = context.WithValue(ctx, types.SystemAdminContextKey, true)
	}
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req.WithContext(ctx))
	return rec
}

// Approving, marking paid and the queue are SuperAdmin routes: an
// organization admin is refused before the service; the buyer routes pass
// who the caller is (their Tổ chức admin role included) to the service.
func TestRefundRoutesAccess(t *testing.T) {
	admin := billingCaller{user: "u-admin", role: types.TenantRoleAdmin}
	super := billingCaller{user: "u-super", role: types.TenantRoleMember, super: true}
	for _, c := range []struct{ method, path, body string }{
		{http.MethodPost, "/api/v1/system/admin/usage/refunds/r1/approve", ""},
		{http.MethodPost, "/api/v1/system/admin/usage/refunds/r1/paid", `{"transfer_ref":"FT1"}`},
		{http.MethodGet, "/api/v1/system/admin/usage/refunds", ""},
	} {
		stub := &refundStub{}
		if rec := serveRefundRoute(t, stub, admin, c.method, c.path, c.body); rec.Code != http.StatusForbidden {
			t.Fatalf("org admin %s %s = %d, want 403", c.method, c.path, rec.Code)
		}
		if len(stub.calls) != 0 {
			t.Fatalf("refused caller reached the service: %v", stub.calls)
		}
		if rec := serveRefundRoute(t, stub, super, c.method, c.path, c.body); rec.Code != http.StatusOK {
			t.Fatalf("super %s %s = %d: %s", c.method, c.path, rec.Code, rec.Body.String())
		}
	}

	stub := &refundStub{}
	if rec := serveRefundRoute(t, stub, admin, http.MethodPost, "/api/v1/billing/orders/WRTEN/refund", `{"reason":"x"}`); rec.Code != http.StatusOK {
		t.Fatalf("request = %d: %s", rec.Code, rec.Body.String())
	}
	serveRefundRoute(t, stub, admin, http.MethodGet, "/api/v1/billing/refunds?scope=tenant", "")
	if want := []string{"request WRTEN u-admin+tenantadmin", "mine tenant:10003 u-admin+tenantadmin"}; strings.Join(stub.calls, "|") != strings.Join(want, "|") {
		t.Fatalf("calls = %v, want %v", stub.calls, want)
	}
}

func (s *refundStub) PostMessage(_ context.Context, a types.UsageRefundActor, id string, in types.UsageRefundMessageInput) (*types.UsageRefundView, error) {
	s.rec("message "+id, a)
	return &types.UsageRefundView{UsageRefund: &types.UsageRefund{ID: id, PayoutAccountNo: in.AccountNo}}, nil
}

// Refund requests and answers carry bank accounts and free text: the access
// log keeps neither body.
func TestRefundRoutesKeepBodiesOutOfTheAccessLog(t *testing.T) {
	var out bytes.Buffer
	logger.SetOutput(&out)
	defer logger.SetOutput(os.Stdout)
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(middleware.Logger(), middleware.ErrorHandler())
	stub := &refundStub{}
	RegisterRefundRoutes(engine.Group("/api/v1"), handler.NewUsageRefundHandler(stub), &rbacGuards{cfg: &config.Config{}})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/billing/refunds/r1/messages",
		strings.NewReader(`{"body":"riêng-tư","account_no":"5210192524","bank_name":"BIDV","account_name":"A"}`))
	req.Header.Set("Content-Type", "application/json")
	ctx := context.WithValue(req.Context(), types.TenantIDContextKey, uint64(10003))
	ctx = context.WithValue(ctx, types.UserIDContextKey, "u-me")
	ctx = types.WithCaller(ctx, types.Caller{TenantID: 10003, UserID: "u-me", Role: types.TenantRoleMember})
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req.WithContext(ctx))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "5210192524") {
		t.Fatalf("message = %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(out.String(), "refunds/r1/messages") {
		t.Fatalf("the request was not logged at all:\n%s", out.String())
	}
	if strings.Contains(out.String(), "5210192524") || strings.Contains(out.String(), "riêng-tư") {
		t.Fatalf("refund bodies were logged:\n%s", out.String())
	}
}
