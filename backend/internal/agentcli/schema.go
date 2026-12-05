package agentcli

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"

	"github.com/goccy/go-yaml"
)

type schema struct {
	OpenAPI    string                                `json:"openapi"`
	Paths      map[string]map[string]json.RawMessage `json:"paths"`
	Components map[string]json.RawMessage            `json:"components"`
	Security   json.RawMessage                       `json:"security"`
}

type operation struct {
	Method      string   `json:"method"`
	Path        string   `json:"path"`
	Summary     string   `json:"summary"`
	OperationID string   `json:"operationId,omitempty"`
	Tags        []string `json:"tags,omitempty"`
}

func (c *client) schema(ctx context.Context) (*schema, error) {
	resp, err := c.request(ctx, "GET", "/openapi.yaml", nil, nil, "", false)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, errors.New("cannot load service OpenAPI (expected HTTP 200)")
	}
	data, err := readLimited(resp.Body)
	if err != nil {
		return nil, err
	}
	data, err = yaml.YAMLToJSON(data)
	if err != nil {
		return nil, errors.New("invalid service OpenAPI YAML")
	}
	var result schema
	if json.Unmarshal(data, &result) != nil || !strings.HasPrefix(result.OpenAPI, "3.") || len(result.Paths) == 0 {
		return nil, errors.New("service must publish an OpenAPI 3 document with paths")
	}
	// The CLI always calls the configured server; it never follows servers/$ref URLs.
	result.expandWorkspacePaths()
	return &result, nil
}

func (s *schema) expandWorkspacePaths() {
	expanded := make(map[string]map[string]json.RawMessage)
	for path, item := range s.Paths {
		var servers []struct {
			URL string `json:"url"`
		}
		if json.Unmarshal(item["servers"], &servers) != nil {
			continue
		}
		for _, server := range servers {
			// Expand the project's documented team workspace prefix without following external servers.
			if server.URL == "/api/teams/{teamId}/workspace" {
				expanded[strings.TrimPrefix(server.URL, "/api")+path] = item
			}
		}
	}
	for path, item := range expanded {
		if s.Paths[path] == nil {
			s.Paths[path] = item
		}
	}
}

func (s *schema) operations(filter string) []operation {
	result := []operation{}
	for path, item := range s.Paths {
		for method, raw := range item {
			if !isMethod(method) {
				continue
			}
			var op operation
			if json.Unmarshal(raw, &op) != nil {
				continue
			}
			op.Method, op.Path = strings.ToUpper(method), path
			if filter == "" || strings.Contains(strings.ToLower(op.Method+" "+path+" "+op.Summary+" "+strings.Join(op.Tags, " ")), strings.ToLower(filter)) {
				result = append(result, op)
			}
		}
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].Path+result[i].Method < result[j].Path+result[j].Method
	})
	return result
}

func isMethod(s string) bool {
	switch strings.ToUpper(s) {
	case "GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS":
		return true
	}
	return false
}

func (s *schema) match(method, path string) (string, map[string]json.RawMessage, error) {
	if item := s.Paths[path]; item != nil {
		if _, exists := item[strings.ToLower(method)]; exists {
			return path, item, nil
		}
		return "", nil, errors.New("method is not published for this path")
	}
	var matches []string
	for template, item := range s.Paths {
		if _, exists := item[strings.ToLower(method)]; !exists {
			continue
		}
		expected, actual := strings.Split(template, "/"), strings.Split(path, "/")
		if len(expected) != len(actual) {
			continue
		}
		ok := true
		for i, segment := range expected {
			if strings.HasPrefix(segment, "{") && strings.HasSuffix(segment, "}") && actual[i] != "" {
				continue
			}
			if segment != actual[i] {
				ok = false
				break
			}
		}
		if ok {
			matches = append(matches, template)
		}
	}
	if len(matches) != 1 {
		return "", nil, errors.New("path/method is missing or ambiguous in service OpenAPI; use api list / api describe")
	}
	return matches[0], s.Paths[matches[0]], nil
}

func (s *schema) describe(method, path string) (any, error) {
	template, item, err := s.match(method, path)
	if err != nil {
		return nil, err
	}
	raw := item[strings.ToLower(method)]
	var op map[string]json.RawMessage
	_ = json.Unmarshal(raw, &op)
	security := op["security"]
	if security == nil {
		security = s.Security
	}
	return map[string]any{"method": method, "path": template, "operation": raw, "pathParameters": item["parameters"], "security": security, "components": s.referencedComponents(raw, item["parameters"], security)}, nil
}

func (s *schema) referencedComponents(inputs ...json.RawMessage) map[string]map[string]json.RawMessage {
	result := map[string]map[string]json.RawMessage{}
	var visit func(any)
	var add func(string, string)
	add = func(category, name string) {
		if result[category] != nil && result[category][name] != nil {
			return
		}
		var entries map[string]json.RawMessage
		if json.Unmarshal(s.Components[category], &entries) != nil || entries[name] == nil {
			return
		}
		if result[category] == nil {
			result[category] = map[string]json.RawMessage{}
		}
		result[category][name] = entries[name]
		var value any
		if json.Unmarshal(entries[name], &value) == nil {
			visit(value)
		}
	}
	visit = func(value any) {
		switch v := value.(type) {
		case map[string]any:
			if ref, ok := v["$ref"].(string); ok {
				parts := strings.Split(ref, "/")
				if len(parts) == 4 && parts[0] == "#" && parts[1] == "components" {
					add(parts[2], parts[3])
				}
			}
			for _, child := range v {
				visit(child)
			}
		case []any:
			for _, child := range v {
				visit(child)
			}
		}
	}
	for _, input := range inputs {
		var value any
		if json.Unmarshal(input, &value) == nil {
			visit(value)
		}
	}
	if len(inputs) > 0 {
		var requirements []map[string]any
		if json.Unmarshal(inputs[len(inputs)-1], &requirements) == nil {
			for _, requirement := range requirements {
				for name := range requirement {
					add("securitySchemes", name)
				}
			}
		}
	}
	return result
}
