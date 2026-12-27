package router

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInvitationCashoutRoutesRequireAuthentication(t *testing.T) {
	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		c.Next()
		assert.True(t, c.GetBool("audit_metadata_only"), "sensitive audit on %s", c.FullPath())
	})
	registerInvitationCashoutRoutes(engine.Group("/api"))
	for _, route := range engine.Routes() {
		path := strings.NewReplacer(":operation", "operation-1", ":id", "TX1").Replace(route.Path)
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, httptest.NewRequest(route.Method, path, nil))
		assert.Equal(t, http.StatusUnauthorized, w.Code, "%s %s", route.Method, path)
	}
	for _, url := range []string{"/api/invitation-cashouts/TX1/receipt/image", "/api/admin/invitation-cashouts/TX1/proofs/current"} {
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, url, nil))
		require.Equal(t, http.StatusUnauthorized, w.Code, url)
	}
}
