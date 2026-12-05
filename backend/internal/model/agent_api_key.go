package model

import "time"

// AgentAPIKey is separate from retired MCP grants so old credentials stay invalid.
type AgentAPIKey struct {
	ID             string     `json:"id" gorm:"primaryKey;size:36"`
	UserID         string     `json:"-" gorm:"index;size:36;not null"`
	Name           string     `json:"name" gorm:"size:100;not null"`
	Scope          string     `json:"scope" gorm:"size:16;not null"`
	TokenHash      string     `json:"-" gorm:"uniqueIndex;size:64;not null"`
	CredentialHash string     `json:"-" gorm:"size:64;not null"`
	Prefix         string     `json:"prefix" gorm:"size:20;not null"`
	ExpiresAt      time.Time  `json:"expiresAt" gorm:"not null"`
	RevokedAt      *time.Time `json:"revokedAt,omitempty"`
	CreatedAt      time.Time  `json:"createdAt"`
}
