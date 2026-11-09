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
)

// A federation peer's question and the legal text answering it must not
// reach the access log: no request body, no response body, no query values.
// The rule rides on the path prefix, so a route registered later is covered
// and the handler sets nothing.
func TestLoggerOmitsFederationBodiesAndQueryValues(t *testing.T) {
	var out bytes.Buffer
	logger.SetOutput(&out)
	defer logger.SetOutput(os.Stdout)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(Logger())
	var handlerSaw string
	echo := func(c *gin.Context) {
		b, _ := c.GetRawData()
		handlerSaw = string(b)
		c.JSON(http.StatusOK, gin.H{"query": "ECHO-" + c.Query("query"), "text": "LEGAL-TEXT-Điều 5"})
	}
	r.POST("/api/v1/federation/search", echo)
	r.GET("/api/v1/federation/documents/:id", echo)
	r.POST("/api/v1/federation/some-future-route", echo)
	r.POST("/api/v1/other", echo)

	body := `{"query":"Người được trợ giúp pháp lý gồm những ai?","limit":8}`
	do := func(method, target, body string) {
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(httptest.NewRecorder(), req)
	}
	do(http.MethodPost, "/api/v1/federation/search", body)
	if handlerSaw != body {
		t.Fatalf("handler must still receive the full body, got %q", handlerSaw)
	}
	do(http.MethodGet, "/api/v1/federation/documents/abc?query=tr%E1%BB%A3+gi%C3%BAp&section=%C4%90i%E1%BB%81u+5", "")
	do(http.MethodPost, "/api/v1/federation/some-future-route?query=secret-q", body)

	got := out.String()
	for _, leak := range []string{"trợ giúp", "tr%E1%BB%A3", "Điều", "%C4%90", "ECHO-", "LEGAL-TEXT", "secret-q",
		"request_body", "response_body"} {
		if strings.Contains(got, leak) {
			t.Fatalf("federation access log leaked %q:\n%s", leak, got)
		}
	}
	for _, want := range []string{"path=/api/v1/federation/search", "/api/v1/federation/documents/abc?query=…&section=…",
		"/api/v1/federation/some-future-route?query=…"} {
		if !strings.Contains(got, want) {
			t.Fatalf("federation access line should keep %q:\n%s", want, got)
		}
	}

	// other routes keep logging bodies as before
	out.Reset()
	do(http.MethodPost, "/api/v1/other", `{"value":"visible-value"}`)
	if got := out.String(); !strings.Contains(got, "visible-value") || !strings.Contains(got, "response_body") {
		t.Fatalf("non-federation route should still log bodies:\n%s", got)
	}
}

func TestIsFederationPath(t *testing.T) {
	for path, want := range map[string]bool{
		"/api/v1/federation":                     true,
		"/api/v1/federation/search":              true,
		"/api/v1/federationx":                    false,
		"/api/v1/system/admin/federation/status": false,
	} {
		if got := isFederationPath(path); got != want {
			t.Errorf("isFederationPath(%q) = %v, want %v", path, got, want)
		}
	}
}
