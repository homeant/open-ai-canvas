package app

import (
	"encoding/json"
	"strings"
	"unicode/utf8"

	"yingce/backend/internal/model"
)

func (s *Service) resolveDramaShotImages(userID, projectID string, inputs []model.DramaShotImageReference) ([]model.DramaShotImageReference, error) {
	if len(inputs) > 4 {
		return nil, BadAuthRequest("每镜最多4张明确图片")
	}
	result := []model.DramaShotImageReference{}
	seen := map[string]bool{}
	for _, ref := range inputs {
		if ref.Role != "first_frame" && ref.Role != "information" {
			return nil, BadAuthRequest("图片角色须为 first_frame/information")
		}
		if ref.CanvasID != "" || ref.NodeID != "" || ref.NodeHash != "" {
			canvas, err := s.repo.CanvasProjectForUser(userID, ref.CanvasID)
			if err != nil {
				return nil, dramaLookupError(err)
			}
			if canvas.ProjectID != projectID {
				return nil, Forbidden("图片画布不属于当前作品")
			}
			doc, err := creationDocument(canvas.PayloadJSON)
			if err != nil {
				return nil, err
			}
			nodes, err := creationObjects(doc["nodes"])
			if err != nil {
				return nil, err
			}
			node := nodes[ref.NodeID]
			if node == nil || node["type"] != "image" {
				return nil, BadAuthRequest("请指定真实图片节点")
			}
			if ref.NodeHash == "" || cloudAgentNodeHash(doc, ref.NodeID) != ref.NodeHash {
				return nil, dramaRevisionConflict(map[string]any{"nodeHash": cloudAgentNodeHash(doc, ref.NodeID)})
			}
			media, field, err := cloudAgentMediaReference(s.repo, userID, projectID, node)
			if err != nil {
				return nil, err
			}
			if field != "referenceImages" {
				return nil, BadAuthRequest("节点不是图片")
			}
			id := strings.TrimPrefix(stringValue(media["storageKey"]), "resource:")
			if ref.ResourceID != "" && ref.ResourceID != id {
				return nil, BadAuthRequest("resourceId 与真实节点不一致")
			}
			ref.ResourceID = id
		}
		resource, err := s.repo.ResourceForUser(userID, ref.ResourceID)
		if err != nil || resource == nil || resource.Kind != "image" || resource.Status != model.ResourceStatusReady {
			return nil, BadAuthRequest("关键图须为当前用户已就绪的图片")
		}
		if seen[ref.ResourceID] {
			return nil, BadAuthRequest("同镜图片重复")
		}
		seen[ref.ResourceID] = true
		if utf8.RuneCountInString(ref.Name) > 120 {
			return nil, BadAuthRequest("图片说明最多120字")
		}
		ref.Name = firstNonEmpty(strings.TrimSpace(ref.Name), "镜头实体信息图")
		result = append(result, ref)
	}
	return result, nil
}

func (s *Service) refreshDramaShotCanvasImage(userID, projectID string, ref model.DramaShotImageReference) (model.DramaShotImageReference, error) {
	if ref.CanvasID == "" || ref.NodeID == "" {
		return ref, BadAuthRequest("这张镜头图片没有可同步的画布节点")
	}
	canvas, err := s.repo.CanvasProjectForUser(userID, ref.CanvasID)
	if err != nil {
		return ref, dramaLookupError(err)
	}
	if canvas.ProjectID != projectID {
		return ref, Forbidden("图片画布不属于当前作品")
	}
	doc, err := creationDocument(canvas.PayloadJSON)
	if err != nil {
		return ref, err
	}
	nodes, err := creationObjects(doc["nodes"])
	if err != nil {
		return ref, err
	}
	node := nodes[ref.NodeID]
	if node == nil || node["type"] != "image" {
		return ref, BadAuthRequest("原画布节点已不存在或不再是图片，请重新绑定")
	}
	media, field, err := cloudAgentMediaReference(s.repo, userID, projectID, node)
	if err != nil {
		return ref, err
	}
	if field != "referenceImages" {
		return ref, BadAuthRequest("原画布节点不再是图片")
	}
	ref.ResourceID = strings.TrimPrefix(stringValue(media["storageKey"]), "resource:")
	ref.NodeHash = cloudAgentNodeHash(doc, ref.NodeID)
	resolved, err := s.resolveDramaShotImages(userID, projectID, []model.DramaShotImageReference{ref})
	if err != nil {
		return ref, err
	}
	return resolved[0], nil
}

func (s *Service) applyDramaShotImageReferenceAction(userID, projectID string, shot *model.DramaShot, action DramaShotImageReferenceAction) error {
	resourceID := strings.TrimSpace(action.ResourceID)
	if resourceID == "" {
		return BadAuthRequest("镜头图片资源缺失")
	}
	refs := dramaShotImages(*shot)
	index := -1
	for i := range refs {
		if refs[i].ResourceID == resourceID {
			index = i
			break
		}
	}
	if index < 0 {
		return BadAuthRequest("镜头图片绑定已变化，请刷新后重试")
	}
	switch action.Operation {
	case "remove":
		refs = append(refs[:index], refs[index+1:]...)
	case "refresh_canvas":
		refreshed, err := s.refreshDramaShotCanvasImage(userID, projectID, refs[index])
		if err != nil {
			return err
		}
		for i := range refs {
			if i != index && refs[i].ResourceID == refreshed.ResourceID {
				return BadAuthRequest("画布当前图片已绑定到这个镜头")
			}
		}
		refs[index] = refreshed
	default:
		return BadAuthRequest("镜头图片操作无效")
	}
	data, err := json.Marshal(refs)
	if err != nil {
		return err
	}
	shot.ImageReferencesJSON = string(data)
	return nil
}

func dramaShotImages(shot model.DramaShot) []model.DramaShotImageReference {
	refs := []model.DramaShotImageReference{}
	_ = json.Unmarshal([]byte(shot.ImageReferencesJSON), &refs)
	return refs
}

func dramaExplicitFirstFrame(shots []model.DramaShot, index int) bool {
	for _, shot := range shots {
		if shot.SegmentIndex == index {
			for _, ref := range dramaShotImages(shot) {
				if ref.Role == "first_frame" {
					return true
				}
			}
		}
	}
	return false
}
