package app

import (
	"encoding/json"
	"sort"
)

func previsEffectiveAspectRatio(shot map[string]any) string {
	if ratio := stringValue(shot["aspectRatio"]); ratio != "" {
		return ratio
	}
	return "9:16"
}

func previsValidateShotStateFields(operation cloudAgentPrevisPatchOperation) error {
	allowed := map[string]bool{"type": true, "id": true, "objectId": true}
	if operation.Type == "shot_object_set" {
		for _, field := range []string{"visible", "position", "rotation", "scale"} {
			allowed[field] = true
		}
	}
	raw, err := json.Marshal(operation)
	if err != nil {
		return err
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		return err
	}
	unsupported := []string{}
	for field := range fields {
		if !allowed[field] {
			unsupported = append(unsupported, field)
		}
	}
	if len(unsupported) > 0 {
		sort.Strings(unsupported)
		err := BadAuthRequest("镜头对象状态不接受这些字段；姿态请使用 shotId + object_update")
		err.Details = map[string]any{"operation": operation.Type, "unsupportedFields": unsupported, "suggestion": "object_update with shotId for pose; object_keyframe_upsert with shotId for animation"}
		return err
	}
	return nil
}
