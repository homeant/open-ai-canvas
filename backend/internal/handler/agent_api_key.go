package handler

import (
	"net/http"
	"strings"
	"time"

	"yingce/backend/internal/model"
	"yingce/backend/internal/service"

	"github.com/gin-gonic/gin"
)

const apiKeyUserContext = "agent_api_key_user"

func APIKeyAuthentication(svc *service.Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		values := c.Request.Header.Values("Authorization")
		// This route already uses Authorization for the upstream provider key.
		// Keep its Cookie contract and never relay an Agent API Key upstream.
		if c.FullPath() == "/api/ai/custom" && len(values) > 0 {
			if strings.Contains(values[0], "yc_agent_") {
				failService(c, service.Forbidden("自定义渠道中转需要登录会话及上游凭据，不能使用 Agent API Key"))
				c.Abort()
				return
			}
			c.Next()
			return
		}
		if len(values) == 0 {
			c.Next()
			return
		}
		// Reject ambiguous credentials rather than falling back to a Cookie.
		parts := strings.Fields(values[0])
		if len(values) != 1 || len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || sessionCookie(c) != "" {
			failService(c, service.Unauthorized("请仅使用一个 Bearer API Key，不能同时携带登录 Cookie"))
			c.Abort()
			return
		}
		user, err := svc.AuthorizeAPIKey(parts[1], c.Request.Method, strings.TrimPrefix(c.Request.URL.Path, "/api"))
		if err != nil {
			failService(c, err)
			c.Abort()
			return
		}
		c.Set(apiKeyUserContext, user)
		c.Next()
	}
}

func RegisterAgentAPIKeyRoutes(r *gin.RouterGroup, svc *service.Service) {
	r.GET("/auth/api-keys", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		keys, err := svc.AgentAPIKeys(user)
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, keys)
	})
	r.POST("/auth/api-keys", func(c *gin.Context) {
		if _, exists := c.Get(apiKeyUserContext); exists {
			failService(c, service.Forbidden("创建 API Key 必须使用登录会话"))
			return
		}
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		if !enforceRateLimit(c, "agent-api-key-create:"+user.ID, 6, time.Minute) {
			return
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 8<<10)
		var req service.CreateAgentAPIKeyRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			fail(c, http.StatusBadRequest, err)
			return
		}
		result, err := svc.CreateAgentAPIKey(sessionCookie(c), req)
		if err != nil {
			failService(c, err)
			return
		}
		c.Header("Cache-Control", "no-store")
		ok(c, result)
	})
	r.DELETE("/auth/api-keys/:id", func(c *gin.Context) {
		user, err := currentUser(c, svc)
		if err != nil {
			failService(c, err)
			return
		}
		if err := svc.RevokeAgentAPIKey(user, c.Param("id")); err != nil {
			failService(c, err)
			return
		}
		ok(c, gin.H{"revoked": true})
	})
}

func authenticatedAPIKeyUser(c *gin.Context) *model.User {
	user, _ := c.Get(apiKeyUserContext)
	result, _ := user.(*model.User)
	return result
}
