package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"yingce/backend/internal/database"
	"yingce/backend/internal/model"
)

func TestAgentAPIKeyMigrationPreservesAuthorization(t *testing.T) {
	for _, driver := range []string{"sqlite", "postgres"} {
		t.Run(driver, func(t *testing.T) {
			cfg := database.Config{Driver: driver, DSN: filepath.Join(t.TempDir(), "target.db")}
			if driver == "postgres" {
				cfg.DSN = os.Getenv("CANVAS_TEST_POSTGRES_DSN")
				if cfg.DSN == "" {
					t.Skip("set CANVAS_TEST_POSTGRES_DSN to test PostgreSQL import")
				}
			}
			source, err := database.Open(database.Config{Driver: "sqlite", DSN: filepath.Join(t.TempDir(), "source.db")})
			if err != nil {
				t.Fatal(err)
			}
			sourceSQL, _ := source.DB()
			t.Cleanup(func() { _ = sourceSQL.Close() })
			target, err := database.Open(cfg)
			if err != nil {
				t.Fatal(err)
			}
			targetSQL, _ := target.DB()
			t.Cleanup(func() { _ = targetSQL.Close() })
			tx := target.Begin()
			if tx.Error != nil {
				t.Fatal(tx.Error)
			}
			defer tx.Rollback()
			if driver == "postgres" {
				schema := fmt.Sprintf("agent_keys_migration_%d", time.Now().UnixNano())
				if err := tx.Exec("CREATE SCHEMA " + schema).Error; err != nil {
					t.Fatal(err)
				}
				if err := tx.Exec("SET LOCAL search_path TO " + schema).Error; err != nil {
					t.Fatal(err)
				}
			}
			if err := source.AutoMigrate(&model.AgentAPIKey{}); err != nil {
				t.Fatal(err)
			}
			if err := tx.AutoMigrate(&model.AgentAPIKey{}); err != nil {
				t.Fatal(err)
			}
			now := time.Now().UTC().Truncate(time.Microsecond)
			key := model.AgentAPIKey{ID: "key", UserID: "owner", Name: "external agent", Scope: "write", TokenHash: strings.Repeat("a", 64), CredentialHash: strings.Repeat("b", 64), Prefix: "yc_agent_fixture", ExpiresAt: now.Add(time.Hour), RevokedAt: &now, CreatedAt: now}
			if err := source.Create(&key).Error; err != nil {
				t.Fatal(err)
			}
			for _, migration := range migrations() {
				if migration.name != "agent_api_keys" {
					continue
				}
				for _, copyRows := range []bool{true, false} {
					if count, err := migration.run(source, tx, copyRows); err != nil || count != 1 {
						t.Fatalf("copy=%v count=%d err=%v", copyRows, count, err)
					}
				}
				var copied model.AgentAPIKey
				if err := tx.First(&copied, "id = ?", key.ID).Error; err != nil {
					t.Fatal(err)
				}
				if copied.UserID != key.UserID || copied.Scope != key.Scope || copied.TokenHash != key.TokenHash || copied.CredentialHash != key.CredentialHash || !copied.ExpiresAt.Equal(key.ExpiresAt) || copied.RevokedAt == nil || !copied.RevokedAt.Equal(*key.RevokedAt) {
					t.Fatal("migration changed Key ownership, credentials or authorization state")
				}
				if err := tx.Model(&copied).Update("scope", "read").Error; err != nil {
					t.Fatal(err)
				}
				if _, err := migration.run(source, tx, false); err == nil {
					t.Fatal("changed Key authorization passed migration verification")
				}
				return
			}
			t.Fatal("Agent API Key migration is not registered")
		})
	}
}
