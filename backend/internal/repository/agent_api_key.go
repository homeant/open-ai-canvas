package repository

import (
	"errors"
	"time"

	"yingce/backend/internal/model"

	"gorm.io/gorm"
)

var ErrAgentAPIKeyLimit = errors.New("最多保留 20 个有效 API Key，请先撤销旧 Key")

func (r *Repository) CreateAgentAPIKey(user *model.User, session *model.AuthSession, key *model.AgentAPIKey) error {
	return r.db.Transaction(func(tx *gorm.DB) error {
		if key.UserID != user.ID {
			return ErrProfileAuthorization
		}
		if err := lockProfileUser(tx, user.ID); err != nil {
			return err
		}
		if err := profileAuthorization(tx, user, session, time.Now(), false); err != nil {
			return err
		}
		var count int64
		if err := tx.Model(&model.AgentAPIKey{}).Where("user_id = ? AND credential_hash = ? AND revoked_at IS NULL AND expires_at > ?", user.ID, key.CredentialHash, time.Now().UTC()).Count(&count).Error; err != nil {
			return err
		}
		if count >= 20 {
			return ErrAgentAPIKeyLimit
		}
		return tx.Create(key).Error
	})
}

func (r *Repository) AgentAPIKeyByHash(hash string) (*model.AgentAPIKey, error) {
	var key model.AgentAPIKey
	err := r.db.Where("token_hash = ?", hash).First(&key).Error
	return &key, err
}

func (r *Repository) AgentAPIKeys(userID string) ([]model.AgentAPIKey, error) {
	keys := []model.AgentAPIKey{}
	err := r.db.Where("user_id = ?", userID).Order("created_at DESC, id DESC").Find(&keys).Error
	return keys, err
}

func (r *Repository) RevokeAgentAPIKey(userID, id string) error {
	result := r.db.Model(&model.AgentAPIKey{}).Where("user_id = ? AND id = ?", userID, id).Update("revoked_at", time.Now())
	if result.Error == nil && result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return result.Error
}
