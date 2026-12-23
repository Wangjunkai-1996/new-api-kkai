package router

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

func TestAcademyMainSite(t *testing.T) {
	for _, tenant := range []int64{-1, 9, 0} {
		r := gin.New()
		r.Use(func(c *gin.Context) {
			if tenant >= 0 {
				common.SetContextKey(c, constant.ContextKeyTenantContext, model.TenantContext{TenantID: tenant})
			}
		})
		registerAcademyRoutes(r.Group("/api"))
		paths := []string{"/api/admin/academy", "/api/academy/articles/1/files/example"}
		if tenant != 0 {
			paths = append(paths, "/api/academy", "/api/academy/articles/1/images/example")
		}
		for _, path := range paths {
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
			if tenant != 0 {
				assert.Equal(t, http.StatusForbidden, w.Code)
			} else {
				assert.Equal(t, http.StatusUnauthorized, w.Code)
			}
		}
	}
}

func TestAcademyPrivateRoutesRequireSession(t *testing.T) {
	r := gin.New()
	registerAcademyRoutes(r.Group("/api"))
	for _, route := range r.Routes() {
		if strings.HasPrefix(route.Path, "/api/admin/") || strings.Contains(route.Path, "/files/") {
			key := route.Method + " " + route.Path
			rule, ok := middleware.AccessTokenRouteRule(key)
			assert.True(t, ok, key)
			assert.Equal(t, "session", rule.Kind(), key)
		}
	}
}
