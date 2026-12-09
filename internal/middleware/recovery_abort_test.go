package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// A handler that aborts a started response with http.ErrAbortHandler gets
// the panic passed on to net/http (which drops the connection), not a JSON
// 500 appended to the body; any other panic is still recovered.
func TestRecoveryRepanicsErrAbortHandler(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(Recovery())
	r.GET("/abort", func(c *gin.Context) {
		c.Status(http.StatusOK)
		_, _ = c.Writer.Write([]byte("PK partial zip"))
		panic(http.ErrAbortHandler)
	})
	r.GET("/boom", func(c *gin.Context) { panic("boom") })

	w := httptest.NewRecorder()
	require.PanicsWithValue(t, http.ErrAbortHandler, func() {
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/abort", nil))
	})
	require.NotContains(t, w.Body.String(), "Internal Server Error")

	w = httptest.NewRecorder()
	require.NotPanics(t, func() { r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/boom", nil)) })
	require.Equal(t, http.StatusInternalServerError, w.Code)
}
