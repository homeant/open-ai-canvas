package auth

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"yingce/backend/internal/model"
	"yingce/backend/internal/repository"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func agentKeyFixture(t *testing.T) (*Service, *gorm.DB, *model.User, string) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, _ := db.DB()
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := db.AutoMigrate(&model.User{}, &model.AuthSession{}, &model.AgentAPIKey{}, &model.UserAPIKey{}); err != nil {
		t.Fatal(err)
	}
	user := &model.User{ID: "owner", Username: "owner", Status: model.UserStatusActive, PasswordHash: "original-password-hash"}
	if err := db.Create(user).Error; err != nil {
		t.Fatal(err)
	}
	session := model.AuthSession{ID: "session", UserID: user.ID, TokenHash: HashToken("session-secret"), ExpiresAt: time.Now().Add(time.Hour)}
	if err := db.Create(&session).Error; err != nil {
		t.Fatal(err)
	}
	return New(repository.New(db), nil, nil), db, user, session.ID + ".session-secret"
}

func TestAgentAPIKeyLifecycleOwnershipAndCredentialRevocation(t *testing.T) {
	svc, db, user, cookie := agentKeyFixture(t)
	result, err := svc.CreateAgentAPIKey(cookie, CreateAgentAPIKeyRequest{Name: "external agent", Scope: "write", ExpiresAt: time.Now().Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Token) != 73 {
		t.Fatal("missing 256-bit random secret")
	}
	var stored model.AgentAPIKey
	if err := db.First(&stored, "id = ?", result.Key.ID).Error; err != nil {
		t.Fatal(err)
	}
	if stored.TokenHash != HashToken(result.Token) || stored.TokenHash == result.Token {
		t.Fatal("token was not hashed")
	}
	keys, err := svc.AgentAPIKeys(user)
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(keys)
	if strings.Contains(string(encoded), result.Token) || strings.Contains(string(encoded), stored.TokenHash) || strings.Contains(string(encoded), stored.CredentialHash) {
		t.Fatal("metadata leaks credential material")
	}
	if _, _, err := svc.CurrentAPIKeyUser(result.Token); err != nil {
		t.Fatal(err)
	}
	foreign := &model.User{ID: "other", Status: model.UserStatusActive}
	if err := svc.RevokeAgentAPIKey(foreign, result.Key.ID); err == nil {
		t.Fatal("cross-account revoke succeeded")
	}
	if err := db.Model(user).Update("status", model.UserStatusDisabled).Error; err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.CurrentAPIKeyUser(result.Token); err == nil {
		t.Fatal("disabled owner authenticated")
	}
	if err := db.Model(user).Update("status", model.UserStatusActive).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(user).Update("password_hash", "changed-password").Error; err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.CurrentAPIKeyUser(result.Token); err == nil {
		t.Fatal("password change did not invalidate key")
	}
	if err := svc.RevokeAgentAPIKey(user, result.Key.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.Model(user).Update("password_hash", "original-password-hash").Error; err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.CurrentAPIKeyUser(result.Token); err == nil {
		t.Fatal("revoked key authenticated")
	}
}

func TestAgentAPIKeyScopeExpiryAndRetiredCredentials(t *testing.T) {
	svc, db, _, cookie := agentKeyFixture(t)
	result, err := svc.CreateAgentAPIKey(cookie, CreateAgentAPIKeyRequest{Name: "reader", Scope: "read", ExpiresAt: time.Now().Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		method, path string
		allowed      bool
	}{
		{"GET", "/projects", true}, {"GET", "/auth/session", true}, {"GET", "/auth/api-keys", true},
		{"POST", "/tasks", false}, {"POST", "/auth/api-keys", false}, {"GET", "/admin/users", false},
		{"POST", "/auth/logout", false}, {"GET", "/chatgpt-plan", false}, {"POST", "/integrations/feishu/events", false},
		{"GET", "/ai/custom", false},
		{"DELETE", "/auth/api-keys/other-key", false}, {"DELETE", "/auth/api-keys/" + result.Key.ID, true},
	} {
		_, err := svc.AuthorizeAPIKey(result.Token, tc.method, tc.path)
		if (err == nil) != tc.allowed {
			t.Fatalf("%s %s allowed=%v err=%v", tc.method, tc.path, tc.allowed, err)
		}
	}
	if err := db.Model(&model.AgentAPIKey{}).Where("id = ?", result.Key.ID).Update("expires_at", time.Now().Add(-time.Second)).Error; err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.CurrentAPIKeyUser(result.Token); err == nil {
		t.Fatal("expired key authenticated")
	}
	legacy := "yc_agent_" + strings.Repeat("a", 64)
	if err := db.Create(&model.UserAPIKey{ID: "legacy", UserID: "owner", TokenHash: HashToken(legacy)}).Error; err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.CurrentAPIKeyUser(legacy); err == nil {
		t.Fatal("retired MCP key was reactivated")
	}
	for _, req := range []CreateAgentAPIKeyRequest{
		{Name: "", Scope: "read", ExpiresAt: time.Now().Add(time.Hour)},
		{Name: "bad", Scope: "admin", ExpiresAt: time.Now().Add(time.Hour)},
		{Name: "bad", Scope: "read", ExpiresAt: time.Now().Add(-time.Hour)},
		{Name: "bad", Scope: "read", ExpiresAt: time.Now().Add(366 * 24 * time.Hour)},
	} {
		if _, err := svc.CreateAgentAPIKey(cookie, req); err == nil {
			t.Fatalf("invalid key request accepted: %+v", req)
		}
	}
}

func TestAgentAPIKeyIssuanceLimitAndRevokedSession(t *testing.T) {
	svc, db, user, cookie := agentKeyFixture(t)
	var first string
	for i := 0; i < 20; i++ {
		result, err := svc.CreateAgentAPIKey(cookie, CreateAgentAPIKeyRequest{Name: "agent", Scope: "write", ExpiresAt: time.Now().Add(time.Hour)})
		if err != nil {
			t.Fatal(err)
		}
		if first == "" {
			first = result.Key.ID
		}
	}
	req := CreateAgentAPIKeyRequest{Name: "overflow", Scope: "read", ExpiresAt: time.Now().Add(time.Hour)}
	if _, err := svc.CreateAgentAPIKey(cookie, req); err == nil {
		t.Fatal("active key limit ignored")
	}
	if err := svc.RevokeAgentAPIKey(user, first); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateAgentAPIKey(cookie, req); err != nil {
		t.Fatal(err)
	}
	if err := db.Where("id = ?", "session").Delete(&model.AuthSession{}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateAgentAPIKey(cookie, req); err == nil {
		t.Fatal("revoked session issued key")
	}
}
