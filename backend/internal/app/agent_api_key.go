package app

import (
	"yingce/backend/internal/auth"
	"yingce/backend/internal/model"
)

type CreateAgentAPIKeyRequest = auth.CreateAgentAPIKeyRequest
type AgentAPIKeyResult = auth.AgentAPIKeyResult

func (s *Service) CreateAgentAPIKey(cookie string, req CreateAgentAPIKeyRequest) (*AgentAPIKeyResult, error) {
	return s.authDomain().CreateAgentAPIKey(cookie, req)
}

func (s *Service) CurrentAPIKeyUser(token string) (*model.User, *model.AgentAPIKey, error) {
	return s.authDomain().CurrentAPIKeyUser(token)
}

func (s *Service) AuthorizeAPIKey(token, method, path string) (*model.User, error) {
	return s.authDomain().AuthorizeAPIKey(token, method, path)
}

func (s *Service) AgentAPIKeys(actor *model.User) ([]model.AgentAPIKey, error) {
	return s.authDomain().AgentAPIKeys(actor)
}

func (s *Service) RevokeAgentAPIKey(actor *model.User, id string) error {
	return s.authDomain().RevokeAgentAPIKey(actor, id)
}
