package app

import "yingce/backend/internal/repository"

func cloudAgentPrevisValidateResourceReferences(repo *repository.Repository, userID, dramaID, episodeID string, operation cloudAgentPrevisPatchOperation) error {
	if operation.ResourceID != nil {
		if err := validateCloudAgentID(*operation.ResourceID, "resourceId", 80); err != nil {
			return err
		}
		resource, err := repo.ResourceForUser(userID, *operation.ResourceID)
		if err != nil {
			return dramaLookupError(err)
		}
		if resource.Status != "ready" {
			return BadAuthRequest("模型资源尚未上传完成")
		}
	}
	if operation.RenderResourceID != nil || operation.RenderKind != nil {
		if operation.Type != "shot_render_set" || operation.RenderResourceID == nil || operation.RenderKind == nil {
			return BadAuthRequest("预览资源字段仅用于 shot_render_set")
		}
		if err := validateCloudAgentID(*operation.RenderResourceID, "renderResourceId", 80); err != nil {
			return err
		}
		resource, err := repo.ResourceForUser(userID, *operation.RenderResourceID)
		if err != nil {
			return dramaLookupError(err)
		}
		expected := "image"
		if *operation.RenderKind == "video" {
			expected = "video"
		} else if *operation.RenderKind != "frame" {
			return BadAuthRequest("renderKind 不受支持")
		}
		if resource.Status != "ready" || resource.Kind != expected {
			return BadAuthRequest("预览资源类型不匹配或尚未就绪")
		}
	}
	if operation.GLTFNodeIndex != nil && (operation.ResourceID == nil || *operation.GLTFNodeIndex < 0 || *operation.GLTFNodeIndex > 511) {
		return BadAuthRequest("gltfNodeIndex 需要有效的 resourceId")
	}
	if operation.DramaCastID != nil {
		if err := validateCloudAgentID(*operation.DramaCastID, "dramaCastId", 80); err != nil {
			return err
		}
		if dramaID == "" {
			return BadAuthRequest("角色绑定需要作品画布")
		}
		if _, err := repo.DramaCast(dramaID, *operation.DramaCastID); err != nil {
			return dramaLookupError(err)
		}
	}
	if operation.DramaShotID != nil {
		if err := validateCloudAgentID(*operation.DramaShotID, "dramaShotId", 80); err != nil {
			return err
		}
		if dramaID == "" || episodeID == "" {
			return BadAuthRequest("镜头关联需要作品和剧集")
		}
		shot, err := repo.DramaShot(dramaID, *operation.DramaShotID)
		if err != nil {
			return dramaLookupError(err)
		}
		if shot.EpisodeID != episodeID {
			return Forbidden("镜头属于其他剧集")
		}
	}
	if operation.AspectRatio != nil {
		if err := cloudAgentPrevisValidateEnum(*operation.AspectRatio, "aspectRatio", "auto", "2.39:1", "21:9", "16:9", "4:3", "1:1", "3:4", "9:16"); err != nil {
			return err
		}
	}
	return nil
}
