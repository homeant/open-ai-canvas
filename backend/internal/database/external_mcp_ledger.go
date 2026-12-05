package database

import (
	"errors"
	"fmt"

	"gorm.io/gorm"
)

const forkSchemaStart int64 = 120

// Move only recognized, contiguous fork ledgers. The enclosing migration
// transaction also applies missing upstream migrations.
func relocateForkMigrations(tx *gorm.DB) error {
	for _, start := range []int64{102, 106, 110} {
		var first schemaMigration
		err := tx.First(&first, "version = ?", start).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		if first.Name == "external_mcp_access" {
			return moveForkMigrations(tx, start)
		}
	}
	return nil
}

func moveForkMigrations(tx *gorm.DB, start int64) error {
	var rows []schemaMigration
	if err := tx.Where("version >= ?", start).Order("version").Find(&rows).Error; err != nil {
		return err
	}
	maxRows := 7
	if start == 110 {
		maxRows++
	}
	if len(rows) > maxRows || (start == 102 && len(rows) != 3) {
		return fmt.Errorf("本地 MCP 迁移账本超出已知范围，拒绝转换")
	}
	tables := [][]string{
		{"user_api_keys", "mcp_clients", "mcp_authorization_codes", "tasks", "projects"},
		{"projects"},
		{"drama_segment_prompt_revisions"},
		{"drama_mutation_receipts", "drama_shots", "drama_segments", "drama_takes"},
		{"drama_audio_versions", "drama_audio_resource_links"},
		{"drama_audio_checks"},
		{"drama_shot_media_reviews"},
		{"cloud_agent_history_archives", "cloud_agent_executions"},
	}
	destinations := make([]schemaMigration, 0, len(rows))
	for i, row := range rows {
		oldVersion := start + int64(i)
		if row.Version != oldVersion {
			return fmt.Errorf("本地 MCP 迁移账本不连续：缺少 %d", oldVersion)
		}
		targetVersion := forkSchemaStart + int64(i)
		if oldVersion == 117 {
			targetVersion = 110
		}
		var expected migration
		for _, item := range schemaMigrations {
			if item.version == targetVersion {
				expected = item
				break
			}
		}
		checksum := expected.checksum
		if oldVersion == 117 {
			// The fork ran the upstream archive migration under its own identity.
			checksum = "sha256:cloud-agent-history-archives-v117-20261124"
		}
		if row.Name != expected.name || row.Checksum != checksum {
			return fmt.Errorf("本地 MCP 迁移 %d 不匹配", oldVersion)
		}
		for _, table := range tables[i] {
			if !tx.Migrator().HasTable(table) {
				return fmt.Errorf("本地 MCP 迁移表缺失：%s", table)
			}
		}
		if i == 1 && !tx.Migrator().HasColumn("projects", "external_request_hash") {
			return errors.New("本地 MCP 迁移字段缺失：projects.external_request_hash")
		}
		if oldVersion == 117 &&
			(!tx.Migrator().HasColumn("cloud_agent_executions", "history_compacted") ||
				!tx.Migrator().HasColumn("cloud_agent_executions", "compacted_at")) {
			return errors.New("本地 Agent 历史归档迁移缺少必要字段")
		}
		destinations = append(destinations, schemaMigration{
			Version: targetVersion, Name: expected.name, Checksum: expected.checksum, AppliedAt: row.AppliedAt,
		})
	}
	for _, row := range rows {
		result := tx.Where("version = ? AND name = ? AND checksum = ?", row.Version, row.Name, row.Checksum).Delete(&schemaMigration{})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return fmt.Errorf("本地 MCP 迁移 %d 转换失败", row.Version)
		}
	}
	return tx.Create(&destinations).Error
}
