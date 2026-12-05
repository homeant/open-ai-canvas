package auth

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"yingce/backend/internal/kernel"
	"yingce/backend/internal/model"
	"yingce/backend/internal/repository"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

type CreateAgentAPIKeyRequest struct {
	Name      string    `json:"name"`
	Scope     string    `json:"scope"`
	ExpiresAt time.Time `json:"expiresAt"`
}

type AgentAPIKeyResult struct {
	Key   model.AgentAPIKey `json:"key"`
	Token string            `json:"token"`
}

func (s *Service) CreateAgentAPIKey(cookie string, req CreateAgentAPIKeyRequest) (*AgentAPIKeyResult, error) {
	user, err := s.CurrentUser(cookie)
	if err != nil {
		return nil, err
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || utf8.RuneCountInString(req.Name) > 100 || strings.ContainsAny(req.Name, "\r\n") {
		return nil, kernel.BadAuthRequest("Key 名称须为 1–100 个字符")
	}
	if req.Scope != "read" && req.Scope != "write" {
		return nil, kernel.BadAuthRequest("scope 须为 read 或 write")
	}
	now := time.Now()
	if !req.ExpiresAt.After(now) || req.ExpiresAt.After(now.Add(365*24*time.Hour)) {
		return nil, kernel.BadAuthRequest("Key 必须设置未来一年内的过期时间")
	}
	sessionID, _ := parseSessionCookie(cookie)
	session, err := s.repo.AuthSession(sessionID)
	if err != nil {
		return nil, err
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return nil, err
	}
	token := "yc_agent_" + hex.EncodeToString(secret)
	key := model.AgentAPIKey{ID: uuid.NewString(), UserID: user.ID, Name: req.Name, Scope: req.Scope, TokenHash: HashToken(token), CredentialHash: repository.ProfileCredentialHash(user.PasswordHash), Prefix: token[:17], ExpiresAt: req.ExpiresAt.UTC(), CreatedAt: now.UTC()}
	if err := s.repo.CreateAgentAPIKey(user, session, &key); err != nil {
		if errors.Is(err, repository.ErrAgentAPIKeyLimit) {
			return nil, kernel.QuotaExceeded(err.Error())
		}
		if errors.Is(err, repository.ErrProfileAuthorization) {
			return nil, kernel.Unauthorized("会话已失效，请重新登录")
		}
		return nil, err
	}
	return &AgentAPIKeyResult{Key: key, Token: token}, nil
}

func (s *Service) CurrentAPIKeyUser(token string) (*model.User, *model.AgentAPIKey, error) {
	invalid := func() (*model.User, *model.AgentAPIKey, error) {
		return nil, nil, kernel.Unauthorized("API Key 无效、已过期或已撤销")
	}
	if len(token) != 73 || !strings.HasPrefix(token, "yc_agent_") {
		return invalid()
	}
	key, err := s.repo.AgentAPIKeyByHash(HashToken(token))
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return invalid()
	}
	if err != nil {
		return nil, nil, err
	}
	if key.RevokedAt != nil || !key.ExpiresAt.After(time.Now()) || (key.Scope != "read" && key.Scope != "write") {
		return invalid()
	}
	user, err := s.repo.User(key.UserID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return invalid()
	}
	if err != nil {
		return nil, nil, err
	}
	if user.Status != model.UserStatusActive {
		return nil, nil, kernel.Forbidden("该账号已被禁用")
	}
	if key.CredentialHash != repository.ProfileCredentialHash(user.PasswordHash) {
		return invalid()
	}
	return user, key, nil
}

func (s *Service) AgentAPIKeys(actor *model.User) ([]model.AgentAPIKey, error) {
	if actor == nil || actor.ID == "" || actor.Status != model.UserStatusActive {
		return nil, kernel.Unauthorized("请先登录")
	}
	return s.repo.AgentAPIKeys(actor.ID)
}

// API Key access delegates business ownership checks to the existing services.
// Account credentials, administrator APIs and OAuth connections require a session.
func (s *Service) AuthorizeAPIKey(token, method, path string) (*model.User, error) {
	user, key, err := s.CurrentAPIKeyUser(token)
	if err != nil {
		return nil, err
	}
	selfRevoke := method == "DELETE" && path == "/auth/api-keys/"+key.ID
	keyManagement := (method == "GET" && path == "/auth/api-keys") || selfRevoke || (method == "DELETE" && strings.HasPrefix(path, "/auth/api-keys/"))
	for _, prefix := range []string{"/auth", "/admin", "/integrations", "/chatgpt-plan", "/ai/custom"} {
		if (path == prefix || strings.HasPrefix(path, prefix+"/")) && !keyManagement && !(method == "GET" && path == "/auth/session") {
			return nil, kernel.Forbidden("该接口需要登录会话，不能使用 API Key")
		}
	}
	if key.Scope == "read" && method != "GET" && method != "HEAD" && method != "OPTIONS" && !selfRevoke {
		return nil, kernel.Forbidden("只读 API Key 不能执行写操作")
	}
	return user, nil
}

func (s *Service) RevokeAgentAPIKey(actor *model.User, id string) error {
	if actor == nil || actor.ID == "" || actor.Status != model.UserStatusActive {
		return kernel.Unauthorized("请先登录")
	}
	if strings.TrimSpace(id) == "" {
		return kernel.BadAuthRequest("Key ID 不能为空")
	}
	err := s.repo.RevokeAgentAPIKey(actor.ID, id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return kernel.NotFound("API Key 不存在")
	}
	return err
}
