package database

import (
	"testing"
	"time"

	"yingce/backend/internal/model"
)

func TestHistoryArchiveUpgradePreservesForkLedgerAndBusinessRows(t *testing.T) {
	db, err := Open(Config{Driver: "sqlite", DSN: "file:history-archive-upgrade?mode=memory&cache=shared"})
	if err != nil {
		t.Fatal(err)
	}
	if err := MigrateSchema(db); err != nil {
		t.Fatal(err)
	}
	// Recreate the previously deployed fork ledger and keep its business tables.
	if err := db.Where("version >= ?", 110).Delete(&schemaMigration{}).Error; err != nil {
		t.Fatal(err)
	}
	applied := time.Date(2026, 11, 24, 8, 0, 0, 0, time.UTC)
	for _, item := range schemaMigrations {
		// Only 120–126 belonged to the deployed fork; later migrations apply normally.
		if item.version < forkSchemaStart || item.version > 126 {
			continue
		}
		if err := db.Create(&schemaMigration{Version: item.version - 10, Name: item.name, Checksum: item.checksum, AppliedAt: applied}).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Create(&schemaMigration{Version: 117, Name: "cloud_agent_history_archives", Checksum: "sha256:cloud-agent-history-archives-v117-20261124", AppliedAt: applied}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO projects (id, name) VALUES (?, ?)", "existing-project", "原有作品").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO cloud_agent_executions (id, user_id, state_json) VALUES (?, ?, ?)", "existing-run", "owner", "checkpoint").Error; err != nil {
		t.Fatal(err)
	}
	for attempt := 0; attempt < 2; attempt++ {
		if err := MigrateSchema(db); err != nil {
			t.Fatal(err)
		}
	}
	for _, item := range schemaMigrations {
		if item.version > 126 || (item.version != 110 && item.version < forkSchemaStart) {
			continue
		}
		var row schemaMigration
		if err := db.First(&row, "version = ?", item.version).Error; err != nil {
			t.Fatal(err)
		}
		if err := validateMigrationRecord(row, item); err != nil || !row.AppliedAt.Equal(applied) {
			t.Fatalf("upgrade changed applied migration %d: %+v, %v", item.version, row, err)
		}
	}
	var project model.Project
	if err := db.First(&project, "id = ?", "existing-project").Error; err != nil || project.Name != "原有作品" {
		t.Fatalf("existing project changed: %v", err)
	}
	var run model.CloudAgentExecution
	if err := db.First(&run, "id = ?", "existing-run").Error; err != nil || run.StateJSON != "checkpoint" || run.HistoryCompacted || run.CompactedAt != nil {
		t.Fatalf("existing run changed: %v", err)
	}
	if !db.Migrator().HasTable(&model.CloudAgentHistoryArchive{}) {
		t.Fatal("archive table missing")
	}
	if err := RequireSchemaVersion(db); err != nil {
		t.Fatal(err)
	}
}
