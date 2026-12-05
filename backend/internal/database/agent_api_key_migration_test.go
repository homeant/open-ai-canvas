package database

import (
	"testing"

	"yingce/backend/internal/model"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestAgentAPIKeyMigrationPreservesRetiredGrants(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, _ := db.DB()
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := db.AutoMigrate(&model.UserAPIKey{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.UserAPIKey{ID: "old", UserID: "owner", TokenHash: "old-hash"}).Error; err != nil {
		t.Fatal(err)
	}
	found := false
	for _, step := range schemaMigrations {
		if step.version != 127 {
			continue
		}
		found = true
		for i := 0; i < 2; i++ {
			if err := step.apply(db); err != nil {
				t.Fatal(err)
			}
		}
	}
	if !found || !db.Migrator().HasTable(&model.AgentAPIKey{}) {
		t.Fatal("missing agent API key migration")
	}
	var old model.UserAPIKey
	if err := db.First(&old, "id = ?", "old").Error; err != nil || old.TokenHash != "old-hash" {
		t.Fatal("retired grants were changed")
	}
	var count int64
	if err := db.Model(&model.AgentAPIKey{}).Count(&count).Error; err != nil || count != 0 {
		t.Fatal("legacy keys were copied into new grants")
	}
}
