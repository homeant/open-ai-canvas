package agentcli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLIRequestsUploadsStreamsAndFailures(t *testing.T) {
	key := "yc_agent_" + strings.Repeat("b", 64)
	t.Setenv("YINGCE_API_KEY", key)
	t.Setenv("YINGCE_URL", "")
	calls := map[string]int{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/openapi.yaml" {
			if r.Header.Get("Authorization") != "" {
				t.Error("discovery sent a secret")
			}
			io.WriteString(w, `{"openapi":"3.0.3","paths":{"/items/{id}":{"get":{"summary":"Read item"},"post":{}},"/upload":{"post":{}},"/events":{"get":{}},"/download":{"get":{}},"/failure":{"get":{}},"/business-failure":{"post":{}},"/redirect":{"get":{}}}}`)
			return
		}
		calls[r.URL.Path]++
		if r.Header.Get("Authorization") != "Bearer "+key || r.Header.Get("Cookie") != "" {
			t.Error("request did not use only API Key authentication")
		}
		switch r.URL.Path {
		case "/api/items/item-1":
			if r.Header.Get("X-Idempotency-Key") != "request-1" {
				t.Error("explicit request header was lost")
			}
			if r.URL.Query().Get("q") != "hello world" {
				t.Error("query was not encoded")
			}
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"code":0,"data":{"id":"item-1"},"msg":"ok"}`)
		case "/api/upload":
			if err := r.ParseMultipartForm(1024); err != nil {
				t.Error(err)
			}
			defer r.MultipartForm.RemoveAll()
			f, _, err := r.FormFile("file")
			if err != nil {
				t.Error(err)
				w.WriteHeader(400)
				return
			}
			defer f.Close()
			data, _ := io.ReadAll(f)
			if string(data) != "asset bytes" || r.FormValue("kind") != "image" {
				t.Error("multipart payload changed")
			}
			io.WriteString(w, `{"code":0,"data":{"uploaded":true},"msg":"ok"}`)
		case "/api/events":
			if r.URL.Query().Get("after") != "7" {
				t.Error("missing replay cursor")
			}
			w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
			io.WriteString(w, "id: 8\nevent: done\ndata: {}\n\n")
		case "/api/download":
			w.Header().Set("Content-Type", "application/zip")
			io.WriteString(w, "archive bytes")
		case "/api/failure":
			w.WriteHeader(403)
			io.WriteString(w, `{"code":40301,"reason":"quota_exceeded","msg":"quota exhausted"}`)
		case "/api/business-failure":
			io.WriteString(w, `{"code":409,"reason":"conflict","msg":"revision changed"}`)
		case "/api/redirect":
			w.Header().Set("Location", "/api/items/item-1?q=hello+world")
			w.WriteHeader(302)
		default:
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	dir := t.TempDir()
	run := func(want int, input string, args ...string) (string, string) {
		t.Helper()
		var out, stderr bytes.Buffer
		full := append([]string{"--config", filepath.Join(dir, "config.json"), "--url", server.URL}, args...)
		code := Run(context.Background(), full, strings.NewReader(input), &out, &stderr)
		if code != want {
			t.Fatalf("%v exit=%d want=%d stdout=%s stderr=%s", args, code, want, &out, &stderr)
		}
		if strings.Contains(out.String()+stderr.String(), key) {
			t.Fatal("CLI output leaked API Key")
		}
		return out.String(), stderr.String()
	}
	run(0, "", "api", "call", "GET", "/items/{id}", "--path", "id=item-1", "--query", "q=hello world", "--header", "X-Idempotency-Key=request-1")
	asset := filepath.Join(dir, "asset.bin")
	if err := os.WriteFile(asset, []byte("asset bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	run(0, "", "api", "call", "POST", "/upload", "--file", "file="+asset, "--form", "kind=image")
	out, _ := run(0, "", "api", "call", "GET", "/events", "--stream", "--after", "7")
	if !strings.Contains(out, "id: 8\n") {
		t.Fatal("SSE framing was not preserved")
	}
	output := filepath.Join(dir, "export.zip")
	run(0, "", "api", "call", "GET", "/download", "--output", output)
	if data, err := os.ReadFile(output); err != nil || string(data) != "archive bytes" {
		t.Fatal("download was not saved")
	}
	_, failure := run(1, "", "api", "call", "GET", "/failure")
	if !strings.Contains(failure, `"code":40301`) || !strings.Contains(failure, `"reason":"quota_exceeded"`) {
		t.Fatal("machine-readable error was lost")
	}
	run(1, `{}`, "api", "call", "POST", "/business-failure", "--data", "-")
	run(1, "", "api", "call", "GET", "/redirect")
	if calls["/api/items/item-1"] != 1 || calls["/api/business-failure"] != 1 {
		t.Fatal("redirect was followed or write was retried")
	}
	run(2, "", "api", "call", "GET", "/not-published")
	run(2, "", "api", "call", "GET", "https://other.invalid/")
	run(2, "", "api", "call", "POST", "/upload", "--data", "{invalid}")
	run(2, "", "api", "call", "GET", "/download", "--header", "Authorization=Bearer other-key")
}

func TestCLIConfigBindingAndTransportBoundary(t *testing.T) {
	key := "yc_agent_" + strings.Repeat("c", 64)
	path := filepath.Join(t.TempDir(), "yingce", "config.json")
	if err := saveConfig(path, config{URL: "https://one.example/api", APIKey: key}); err != nil {
		t.Fatal(err)
	}
	saved, err := loadConfig(path)
	if err != nil || saved.APIKey != key {
		t.Fatal("config was not saved")
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("config is not private")
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadConfig(path); err == nil {
		t.Fatal("world-readable config was accepted")
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("YINGCE_API_KEY", "")
	contacted := false
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { contacted = true }))
	defer other.Close()
	var out, stderr bytes.Buffer
	if code := Run(context.Background(), []string{"--config", path, "--url", other.URL, "auth", "status"}, strings.NewReader(""), &out, &stderr); code != 1 || contacted {
		t.Fatal("saved key was reused for another server")
	}
	for _, base := range []string{"http://remote.example", "https://user:secret@example.com", "https://example.com/api?key=secret", "https://example.com/other", "file:///tmp/secret"} {
		if _, err := normalizeURL(base); err == nil {
			t.Fatalf("unsafe URL accepted: %s", base)
		}
	}
	for _, path := range []string{"//other.example/api", "/../auth", "/%2e%2e/auth", "/tasks?token=secret", "/tasks#fragment", "/foo\\bar"} {
		if validatePath(path) == nil {
			t.Fatalf("unsafe path accepted: %s", path)
		}
	}
	if base, err := normalizeURL("http://127.0.0.1:8080"); err != nil || base != "http://127.0.0.1:8080/api" {
		t.Fatal("loopback development rejected")
	}
}

func TestCLIDescriptionResolvesOnlyReferencedSchemasAndTeamPaths(t *testing.T) {
	var spec schema
	if err := json.Unmarshal([]byte(`{"openapi":"3.0.3","security":[{"agentAPIKey":[]}],"paths":{"/tasks":{"servers":[{"url":"/api"},{"url":"/api/teams/{teamId}/workspace"}],"get":{"responses":{"200":{"$ref":"#/components/responses/Envelope"}}}}},"components":{"securitySchemes":{"agentAPIKey":{"type":"http","scheme":"bearer"}},"responses":{"Envelope":{"schema":{"$ref":"#/components/schemas/Recursive"}}},"schemas":{"Recursive":{"properties":{"next":{"$ref":"#/components/schemas/Recursive"}}},"Unrelated":{"type":"string"}}}}`), &spec); err != nil {
		t.Fatal(err)
	}
	spec.expandWorkspacePaths()
	if _, _, err := spec.match("GET", "/teams/team-1/workspace/tasks"); err != nil {
		t.Fatal(err)
	}
	description, err := spec.describe("GET", "/tasks")
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(description)
	if strings.Contains(string(data), "Unrelated") || !strings.Contains(string(data), "Recursive") || !strings.Contains(string(data), "agentAPIKey") {
		t.Fatal("reference resolution lost required schemas or included unrelated ones")
	}
}
