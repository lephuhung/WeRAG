package middleware

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
)

// A secret setting is saved as {"value": "<secret>"}: the field name says
// nothing, so the handler flags the request and the logger drops the body.
func TestLoggerOmitsFlaggedRequestBody(t *testing.T) {
	var out bytes.Buffer
	logger.SetOutput(&out)
	defer logger.SetOutput(os.Stdout)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(Logger())
	r.PUT("/s/:key", func(c *gin.Context) {
		if c.Param("key") == "secret" {
			c.Set(types.LogOmitRequestBodyContextKey.String(), true)
		}
		c.Status(http.StatusOK)
	})
	put := func(key, body string) {
		req := httptest.NewRequest(http.MethodPut, "/s/"+key, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(httptest.NewRecorder(), req)
	}

	put("secret", `{"value":"S3CRET-0123456789abcdef0123456789abcdef"}`)
	put("plain", `{"value":"visible-value"}`)
	if strings.Contains(out.String(), "S3CRET") {
		t.Fatalf("flagged request body was logged:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "visible-value") {
		t.Fatalf("other request bodies should still be logged:\n%s", out.String())
	}
}

// A response carrying personal data (a refund's bank account) is flagged
// the same way and left out of the access log.
func TestLoggerOmitsFlaggedResponseBody(t *testing.T) {
	var out bytes.Buffer
	logger.SetOutput(&out)
	defer logger.SetOutput(os.Stdout)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(Logger())
	r.GET("/r/:kind", func(c *gin.Context) {
		if c.Param("kind") == "private" {
			c.Set(types.LogOmitResponseBodyContextKey.String(), true)
		}
		c.JSON(http.StatusOK, gin.H{"value": "ACCT-" + c.Param("kind")})
	})
	for _, k := range []string{"private", "plain"} {
		r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/r/"+k, nil))
	}
	if strings.Contains(out.String(), "ACCT-private") {
		t.Fatalf("flagged response body was logged:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "ACCT-plain") {
		t.Fatalf("other response bodies should still be logged:\n%s", out.String())
	}
}

// A refund request refused before its route runs (401 from auth) still
// keeps its body out of the log: the logger knows the refund paths, and the
// payout field names are masked in any body.
func TestLoggerKeepsRefundBodiesOutEvenWhenRefused(t *testing.T) {
	var out bytes.Buffer
	logger.SetOutput(&out)
	defer logger.SetOutput(os.Stdout)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(Logger())
	deny := func(c *gin.Context) { c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"}) }
	r.POST("/api/v1/billing/refunds/:id/messages", deny)
	r.POST("/api/v1/other", deny)
	post := func(path, body string) {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(httptest.NewRecorder(), req)
	}
	post("/api/v1/billing/refunds/r1/messages", `{"body":"riêng-tư","account_no":"5210192524"}`)
	post("/api/v1/other", `{"payout_account_no":"1111222233","bank_name":"NGAN-HANG-X","account_name":"CHU-TK","note":"visible-note"}`)
	got := out.String()
	if !strings.Contains(got, "/api/v1/billing/refunds/r1/messages") || !strings.Contains(got, "401") {
		t.Fatalf("the refused request was not logged:\n%s", got)
	}
	for _, secret := range []string{"5210192524", "riêng-tư", "1111222233", "NGAN-HANG-X", "CHU-TK"} {
		if strings.Contains(got, secret) {
			t.Fatalf("%q was logged:\n%s", secret, got)
		}
	}
	if !strings.Contains(got, "visible-note") {
		t.Fatalf("other fields should still be logged:\n%s", got)
	}
}

func TestRefundTrafficPaths(t *testing.T) {
	for path, want := range map[string]bool{
		"/api/v1/billing/refunds":                      true,
		"/api/v1/billing/refunds/r1/messages":          true,
		"/api/v1/system/admin/usage/refunds/r1/paid":   true,
		"/api/v1/billing/orders/WR1/refund":            true,
		"/api/v1/billing/orders/WR1/refund-quote":      true,
		"/api/v1/system/admin/usage/orders/o1/refund":  true,
		"/api/v1/billing/orders/WR1/receipt":           false,
		"/api/v1/system/admin/usage/orders/o1/confirm": false,
	} {
		if got := refundTraffic(path); got != want {
			t.Errorf("refundTraffic(%q) = %v, want %v", path, got, want)
		}
	}
}
