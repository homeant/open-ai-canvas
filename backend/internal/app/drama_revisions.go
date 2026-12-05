package app

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"time"

	"yingce/backend/internal/model"
)

func dramaContentRevision(value any) string {
	data, _ := json.Marshal(value)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func dramaRevisionConflict(current map[string]any) *AppError {
	err := NewAppError(409, "内容版本已改变，请重新读取后再提交")
	err.Details = current
	return err
}

// Timestamps and display positions outside this segment do not invalidate its script.
func dramaShotRevision(shots []model.DramaShot, index int) string {
	rows := []model.DramaShot{}
	for _, shot := range shots {
		if index < 0 || shot.SegmentIndex == index {
			shot.CreatedAt, shot.UpdatedAt = time.Time{}, time.Time{}
			shot.Position = len(rows)
			rows = append(rows, shot)
		}
	}
	return dramaContentRevision(rows)
}
