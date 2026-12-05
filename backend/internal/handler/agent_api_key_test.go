package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"yingce/backend/internal/agentcli"
	"yingce/backend/internal/auth"
	"yingce/backend/internal/database"
	"yingce/backend/internal/model"
	"yingce/backend/internal/repository"
	"yingce/backend/internal/service"

	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
)

func TestAgentAPIKeyHTTPAndCLIEndToEnd(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := database.Open(database.Config{Driver: "sqlite", DSN: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, _ := db.DB()
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := database.MigrateSchema(db); err != nil {
		t.Fatal(err)
	}
	password := "Agent-test-password-123!"
	hash, _ := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	user := &model.User{ID: "cli-owner", Username: "cli-owner", PasswordHash: string(hash), Status: model.UserStatusActive, Role: model.UserRoleUser}
	if err := db.Create(user).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.AuthSession{ID: "cli-session", UserID: user.ID, TokenHash: auth.HashToken("cookie-token"), ExpiresAt: time.Now().Add(time.Hour)}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.Task{ID: "foreign-task", UserID: "other", Status: model.TaskStatusSucceeded}).Error; err != nil {
		t.Fatal(err)
	}
	svc := service.New(repository.New(db), t.TempDir())
	previous := runtimeService
	ConfigureRuntime(svc)
	t.Cleanup(func() { ConfigureRuntime(previous); svc.Close() })
	router := gin.New()
	RegisterCanvasAPI(router.Group("/api"), svc)
	server := httptest.NewServer(router)
	t.Cleanup(server.Close)
	configPath := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("YINGCE_API_KEY", "")
	t.Setenv("YINGCE_URL", "")
	t.Setenv("YINGCE_TURNSTILE_TOKEN", "")
	run := func(want int, input string, args ...string) string {
		t.Helper()
		var out, stderr bytes.Buffer
		full := append([]string{"--url", server.URL, "--config", configPath}, args...)
		code := agentcli.Run(context.Background(), full, strings.NewReader(input), &out, &stderr)
		if code != want {
			t.Fatalf("%v exit=%d want=%d stdout=%s stderr=%s", args, code, want, &out, &stderr)
		}
		return out.String() + stderr.String()
	}
	loginOutput := run(0, password+"\n", "auth", "login", "--username", user.Username, "--password-stdin", "--scope", "write")
	saved, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		APIKey string `json:"apiKey"`
		KeyID  string `json:"keyId"`
	}
	if err := json.Unmarshal(saved, &cfg); err != nil || cfg.APIKey == "" || cfg.KeyID == "" {
		t.Fatalf("invalid config: %v", err)
	}
	if strings.Contains(loginOutput, cfg.APIKey) || strings.Contains(string(saved), password) || strings.Contains(string(saved), "session") {
		t.Fatal("bootstrap leaked a secret or persisted a Cookie")
	}
	var sessionCount int64
	if err := db.Model(&model.AuthSession{}).Where("user_id = ?", user.ID).Count(&sessionCount).Error; err != nil || sessionCount != 1 {
		t.Fatalf("bootstrap login session was not revoked: count=%d err=%v", sessionCount, err)
	}
	if output := run(0, "", "api", "list", "--filter", "/tasks"); !strings.Contains(output, `"method":"GET"`) {
		t.Fatal("OpenAPI discovery failed")
	}
	run(0, "", "auth", "status")
	run(0, "", "api", "describe", "GET", "/tasks/{id}")
	run(0, "", "api", "call", "GET", "/tasks", "--query", "pageSize=5")
	assetPath := filepath.Join(t.TempDir(), "reference.png")
	var asset bytes.Buffer
	if err := png.Encode(&asset, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(assetPath, asset.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	uploaded := run(0, "", "api", "call", "POST", "/resources", "--file", "file="+assetPath, "--form", "kind=image")
	var upload struct {
		Resource struct {
			ID string `json:"id"`
		} `json:"resource"`
	}
	if err := json.Unmarshal([]byte(uploaded), &upload); err != nil || upload.Resource.ID == "" {
		t.Fatalf("invalid upload response: %s", uploaded)
	}
	downloadPath := filepath.Join(t.TempDir(), "download.png")
	run(0, "", "api", "call", "GET", "/resources/{id}/file", "--path", "id="+upload.Resource.ID, "--query", "purpose=browser-process", "--output", downloadPath)
	if received, err := os.ReadFile(downloadPath); err != nil || !bytes.Equal(received, asset.Bytes()) {
		t.Fatal("real backend upload/download changed the resource")
	}
	run(1, "", "api", "call", "GET", "/tasks/{id}", "--path", "id=foreign-task")
	metadata := run(0, "", "keys", "list")
	if strings.Contains(metadata, cfg.APIKey) || strings.Contains(metadata, auth.HashToken(cfg.APIKey)) {
		t.Fatal("key list leaked credentials")
	}
	request := func(method, path, token, cookie string, status int) {
		t.Helper()
		r := httptest.NewRequest(method, path, nil)
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		if cookie != "" {
			r.AddCookie(&http.Cookie{Name: service.SessionCookieName, Value: cookie})
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s status=%d want=%d body=%s", method, path, w.Code, status, w.Body.String())
		}
	}
	request("GET", "/api/tasks", "invalid", "cli-session.cookie-token", 401)
	request("GET", "/api/tasks", cfg.APIKey, "cli-session.cookie-token", 401)
	request("GET", "/api/admin/users", cfg.APIKey, "", 403)
	request("POST", "/api/auth/api-keys", cfg.APIKey, "", 403)
	request("POST", "/api/ai/custom", cfg.APIKey, "", 403)
	reader, err := svc.CreateAgentAPIKey("cli-session.cookie-token", service.CreateAgentAPIKeyRequest{Name: "reader", Scope: "read", ExpiresAt: time.Now().Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	request("POST", "/api/tasks", reader.Token, "", 403)
	request("DELETE", "/api/auth/api-keys/"+cfg.KeyID, reader.Token, "", 403)
	request("DELETE", "/api/auth/api-keys/"+reader.Key.ID, reader.Token, "", 200)
	run(0, "", "keys", "revoke", cfg.KeyID)
	run(1, "", "api", "call", "GET", "/tasks")
	request("GET", "/api/tasks", "", "cli-session.cookie-token", 200)
	var keys []model.AgentAPIKey
	if err := db.Find(&keys).Error; err != nil {
		t.Fatal(err)
	}
	for _, key := range keys {
		if key.RevokedAt == nil {
			t.Fatal(fmt.Sprintf("key %s was not revoked", key.ID))
		}
	}
}

func TestAgentAPIKeyMiddlewarePreservesCustomRelayCredentials(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	api := router.Group("/api")
	api.Use(APIKeyAuthentication(&service.Service{}))
	api.POST("/ai/custom", func(c *gin.Context) {
		if c.GetHeader("Authorization") != "Bearer provider-secret" {
			t.Error("upstream credentials were changed")
		}
		c.Status(204)
	})
	r := httptest.NewRequest("POST", "/api/ai/custom", nil)
	r.Header.Set("Authorization", "Bearer provider-secret")
	r.AddCookie(&http.Cookie{Name: service.SessionCookieName, Value: "valid-cookie"})
	w := httptest.NewRecorder()
	router.ServeHTTP(w, r)
	if w.Code != 204 {
		t.Fatalf("existing relay authentication was intercepted: %d %s", w.Code, w.Body.String())
	}
}
