package agentcli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const usage = `yingce [--url ORIGIN] [--config FILE] [--timeout 60s] COMMAND
  auth login --username NAME --password-stdin [--scope read|write] [--expires-in 2160h] [--name NAME]
  auth set-key                    Read an existing API Key from stdin and save it
  auth status                     Show the authenticated user (no secrets)
  auth clear                      Remove local config; does not revoke remote keys
  keys list                       List your API Key metadata
  keys revoke ID                  Revoke one of your keys
  api list [--filter TEXT]         Discover operations from the service OpenAPI
  api describe METHOD PATH        Show an operation and its schemas
  api call METHOD PATH [--path name=value] [--query name=value] [--data JSON|@FILE|-]
           [--header name=value] [--file field=FILE] [--form field=value] [--stream] [--after EVENT_ID] [--output FILE]
Global flags precede COMMAND. Paths are relative to /api. All JSON output is machine-readable.
Environment: YINGCE_URL, YINGCE_API_KEY, YINGCE_CONFIG, YINGCE_TURNSTILE_TOKEN.
Exit codes: 0 success, 1 API/network/I/O failure, 2 invalid arguments. No automatic retries.
`

type runner struct {
	in         io.Reader
	out        io.Writer
	err        io.Writer
	configPath string
	c          *client
}

func Run(ctx context.Context, args []string, in io.Reader, out, stderr io.Writer) int {
	r := &runner{in: in, out: out, err: stderr}
	err := r.run(ctx, args)
	if err == nil {
		return 0
	}
	var failure *cliError
	if !errors.As(err, &failure) {
		failure = &cliError{Kind: "cli_error", Msg: err.Error()}
	}
	if r.c != nil && r.c.key != "" {
		failure.Msg = strings.ReplaceAll(failure.Msg, r.c.key, "[redacted]")
	}
	_ = json.NewEncoder(stderr).Encode(failure)
	if failure.Kind == "usage_error" {
		return 2
	}
	return 1
}

func badArgs(message string) error { return &cliError{Kind: "usage_error", Msg: message} }

func flags(name string) *flag.FlagSet {
	f := flag.NewFlagSet(name, flag.ContinueOnError)
	f.SetOutput(io.Discard)
	return f
}

func (r *runner) print(value any) error {
	return json.NewEncoder(r.out).Encode(value)
}

func (r *runner) run(ctx context.Context, args []string) error {
	f := flags("yingce")
	base := f.String("url", os.Getenv("YINGCE_URL"), "API origin")
	f.StringVar(&r.configPath, "config", defaultConfigPath(), "config file")
	timeout := f.Duration("timeout", 60*time.Second, "HTTP timeout, 0 disables")
	if err := f.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			_, err = io.WriteString(r.out, usage)
			return err
		}
		return badArgs("invalid global flags; use --help")
	}
	args = f.Args()
	if len(args) == 0 || (len(args) == 1 && args[0] == "help") {
		_, err := io.WriteString(r.out, usage)
		return err
	}
	if *timeout < 0 {
		return badArgs("--timeout cannot be negative")
	}
	if len(args) == 2 && args[0] == "auth" && args[1] == "clear" {
		if err := os.Remove(r.configPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return errors.New("cannot remove CLI config")
		}
		return r.print(map[string]any{"cleared": true, "remoteKeysRevoked": false})
	}
	saved, err := loadConfig(r.configPath)
	if err != nil {
		return err
	}
	if *base == "" {
		*base = saved.URL
	}
	if *base == "" {
		return badArgs("set --url or YINGCE_URL to your service origin")
	}
	normalized, err := normalizeURL(*base)
	if err != nil {
		return badArgs(err.Error())
	}
	key := os.Getenv("YINGCE_API_KEY")
	if key == "" && saved.URL == normalized {
		key = saved.APIKey
	}
	r.c = newClient(normalized, key, *timeout)
	if len(args) < 2 {
		return badArgs("a subcommand is required; use --help")
	}
	switch args[0] {
	case "auth":
		return r.auth(ctx, args[1:])
	case "keys":
		if args[1] == "list" && len(args) == 2 {
			data, err := r.c.json(ctx, "GET", "/auth/api-keys", nil, true)
			if err != nil {
				return err
			}
			return r.print(data)
		}
		if args[1] == "revoke" && len(args) == 3 && args[2] != "" {
			data, err := r.c.json(ctx, "DELETE", "/auth/api-keys/"+url.PathEscape(args[2]), nil, true)
			if err != nil {
				return err
			}
			return r.print(data)
		}
		return badArgs("use keys list or keys revoke ID")
	case "api":
		return r.api(ctx, args[1:])
	}
	return badArgs("unknown command; use --help")
}

func (r *runner) auth(ctx context.Context, args []string) error {
	switch args[0] {
	case "status":
		if len(args) != 1 {
			return badArgs("auth status takes no arguments")
		}
		data, err := r.c.json(ctx, "GET", "/auth/session", nil, true)
		if err != nil {
			return err
		}
		return r.print(data)
	case "set-key":
		if len(args) != 1 {
			return badArgs("auth set-key reads the key from stdin")
		}
		data, err := io.ReadAll(io.LimitReader(r.in, 1024))
		if err != nil {
			return errors.New("cannot read API Key from stdin")
		}
		r.c.key = strings.TrimSpace(string(data))
		if len(r.c.key) != 73 || !strings.HasPrefix(r.c.key, "yc_agent_") {
			return badArgs("invalid API Key format")
		}
		if _, err := r.c.json(ctx, "GET", "/auth/session", nil, true); err != nil {
			return err
		}
		if err := saveConfig(r.configPath, config{URL: r.c.base, APIKey: r.c.key}); err != nil {
			return err
		}
		return r.print(map[string]any{"configured": true, "url": r.c.base})
	case "login":
		f := flags("auth login")
		username := f.String("username", "", "username/email")
		passwordStdin := f.Bool("password-stdin", false, "read password from stdin")
		scope := f.String("scope", "read", "read or write")
		ttl := f.Duration("expires-in", 90*24*time.Hour, "key lifetime")
		name := f.String("name", "external-agent", "key name")
		if f.Parse(args[1:]) != nil || f.NArg() != 0 || *username == "" || !*passwordStdin || (*scope != "read" && *scope != "write") || *ttl <= 0 || *ttl > 365*24*time.Hour || strings.TrimSpace(*name) == "" {
			return badArgs("auth login requires --username and --password-stdin; scope read|write; expires-in 1ns..8760h")
		}
		password, err := io.ReadAll(io.LimitReader(r.in, (64<<10)+1))
		if err != nil || len(password) > 64<<10 {
			return badArgs("cannot read password (maximum 64 KiB)")
		}
		password = []byte(strings.TrimSuffix(strings.TrimSuffix(string(password), "\n"), "\r"))
		if len(password) == 0 {
			return badArgs("password cannot be empty")
		}
		bootstrap := newClient(r.c.base, "", r.c.http.Timeout)
		bootstrap.http.Jar, _ = cookiejar.New(nil)
		_, err = bootstrap.json(ctx, "POST", "/auth/login", map[string]any{"username": *username, "password": string(password), "turnstileToken": os.Getenv("YINGCE_TURNSTILE_TOKEN")}, false)
		if err != nil {
			return err
		}
		// The temporary login session is never persisted. Revoke it even if key issuance fails.
		defer func() {
			logoutCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if _, err := bootstrap.json(logoutCtx, "POST", "/auth/logout", nil, false); err != nil {
				_, _ = io.WriteString(r.err, "{\"warning\":\"temporary login session could not be revoked; no Cookie was saved\"}\n")
			}
		}()
		data, err := bootstrap.json(ctx, "POST", "/auth/api-keys", map[string]any{"name": *name, "scope": *scope, "expiresAt": time.Now().Add(*ttl).UTC()}, true)
		if err != nil {
			return err
		}
		var result struct {
			Key struct {
				ID        string    `json:"id"`
				Scope     string    `json:"scope"`
				ExpiresAt time.Time `json:"expiresAt"`
			} `json:"key"`
			Token string `json:"token"`
		}
		if json.Unmarshal(data, &result) != nil || result.Token == "" || result.Key.ID == "" {
			return errors.New("invalid key issuance response")
		}
		r.c.key = result.Token
		if err := saveConfig(r.configPath, config{URL: r.c.base, APIKey: result.Token, KeyID: result.Key.ID}); err != nil {
			if _, revokeErr := r.c.json(ctx, "DELETE", "/auth/api-keys/"+url.PathEscape(result.Key.ID), nil, true); revokeErr != nil {
				_, _ = fmt.Fprintf(r.err, "{\"warning\":\"unsaved key could not be revoked\",\"keyId\":%q}\n", result.Key.ID)
			}
			return err
		}
		return r.print(map[string]any{"configured": true, "url": r.c.base, "keyId": result.Key.ID, "scope": result.Key.Scope, "expiresAt": result.Key.ExpiresAt})
	}
	return badArgs("use auth login, set-key, status or clear")
}

type pairs []string

func (p *pairs) String() string         { return strings.Join(*p, ",") }
func (p *pairs) Set(value string) error { *p = append(*p, value); return nil }
func splitPair(value string) (string, string, error) {
	key, val, ok := strings.Cut(value, "=")
	if !ok || key == "" {
		return "", "", badArgs("expected name=value")
	}
	return key, val, nil
}

func (r *runner) api(ctx context.Context, args []string) error {
	if args[0] == "list" {
		f := flags("api list")
		filter := f.String("filter", "", "filter operations")
		if f.Parse(args[1:]) != nil || f.NArg() != 0 {
			return badArgs("use api list [--filter TEXT]")
		}
		spec, err := r.c.schema(ctx)
		if err != nil {
			return err
		}
		return r.print(spec.operations(*filter))
	}
	if len(args) < 3 || (args[0] != "describe" && args[0] != "call") || !isMethod(args[1]) {
		return badArgs("use api describe METHOD PATH or api call METHOD PATH [flags]")
	}
	method, path := strings.ToUpper(args[1]), args[2]
	if err := validatePath(path); err != nil {
		return badArgs(err.Error())
	}
	if args[0] == "describe" {
		if len(args) != 3 {
			return badArgs("api describe takes METHOD PATH")
		}
		spec, err := r.c.schema(ctx)
		if err != nil {
			return err
		}
		description, err := spec.describe(method, path)
		if err != nil {
			return badArgs(err.Error())
		}
		return r.print(description)
	}
	return r.call(ctx, method, path, args[3:])
}

func (r *runner) call(ctx context.Context, method, path string, args []string) error {
	f := flags("api call")
	var pathParams, queryParams, files, forms, headerParams pairs
	f.Var(&pathParams, "path", "path parameter name=value")
	f.Var(&queryParams, "query", "query parameter name=value (repeatable)")
	f.Var(&files, "file", "multipart field=filename")
	f.Var(&forms, "form", "multipart field=value")
	f.Var(&headerParams, "header", "request header name=value; authentication and transport headers are reserved")
	data := f.String("data", "", "JSON, @file, or - for stdin")
	stream := f.Bool("stream", false, "copy SSE to stdout")
	output := f.String("output", "", "download to file")
	after := f.String("after", "", "SSE replay cursor (after query parameter)")
	if f.Parse(args) != nil || f.NArg() != 0 || (*data != "" && (len(files)+len(forms) > 0)) || (*stream && *output != "") {
		return badArgs("invalid api call flags; JSON and multipart are mutually exclusive; stream and output are mutually exclusive")
	}
	for _, pair := range pathParams {
		key, val, err := splitPair(pair)
		if err != nil {
			return err
		}
		placeholder := "{" + key + "}"
		if !strings.Contains(path, placeholder) || val == "" {
			return badArgs("unknown or empty path parameter")
		}
		path = strings.ReplaceAll(path, placeholder, url.PathEscape(val))
	}
	if strings.ContainsAny(path, "{}") {
		return badArgs("supply every path parameter with --path name=value")
	}
	if err := validatePath(path); err != nil {
		return badArgs(err.Error())
	}
	query := url.Values{}
	for _, pair := range queryParams {
		key, val, err := splitPair(pair)
		if err != nil {
			return err
		}
		query.Add(key, val)
	}
	if *after != "" {
		query.Set("after", *after)
	}
	headers := http.Header{}
	for _, pair := range headerParams {
		name, value, err := splitPair(pair)
		if err != nil {
			return err
		}
		switch strings.ToLower(strings.TrimSpace(name)) {
		case "authorization", "cookie", "set-cookie", "host", "proxy-authorization", "content-type", "content-length", "transfer-encoding":
			return badArgs("authentication and transport headers cannot be overridden")
		}
		if strings.ContainsAny(name+value, "\r\n") {
			return badArgs("headers cannot contain newlines")
		}
		headers.Add(name, value)
	}
	spec, err := r.c.schema(ctx)
	if err != nil {
		return err
	}
	if _, _, err := spec.match(method, path); err != nil {
		return badArgs(err.Error())
	}
	var body io.Reader
	contentType := ""
	if *data != "" {
		var raw []byte
		switch {
		case *data == "-":
			raw, err = readLimited(r.in)
		case strings.HasPrefix(*data, "@"):
			var file *os.File
			file, err = os.Open(strings.TrimPrefix(*data, "@"))
			if err == nil {
				raw, err = readLimited(file)
				_ = file.Close()
			}
		default:
			raw = []byte(*data)
		}
		if err != nil {
			return errors.New("cannot read request JSON")
		}
		if !json.Valid(raw) {
			return badArgs("--data must contain valid JSON")
		}
		body, contentType = strings.NewReader(string(raw)), "application/json"
	} else if len(files)+len(forms) > 0 {
		file, kind, err := multipartBody(files, forms)
		if err != nil {
			return err
		}
		defer os.Remove(file.Name())
		defer file.Close()
		body, contentType = file, kind
	}
	resp, err := r.c.request(ctx, method, path, query, body, contentType, true, headers)
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, err := decodeResponse(resp)
		return err
	}
	if *stream {
		defer resp.Body.Close()
		if !strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream") {
			return errors.New("expected text/event-stream; request was not retried")
		}
		_, err := io.Copy(r.out, resp.Body)
		if err != nil {
			return errors.New("event stream disconnected; resume explicitly with --after EVENT_ID")
		}
		return nil
	}
	if *output != "" && !strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "json") {
		defer resp.Body.Close()
		if err := download(*output, resp.Body); err != nil {
			return err
		}
		return r.print(map[string]any{"output": *output})
	}
	result, err := decodeResponse(resp)
	if err != nil {
		return err
	}
	if *output != "" {
		if err := download(*output, strings.NewReader(string(result)+"\n")); err != nil {
			return err
		}
		return r.print(map[string]any{"output": *output})
	}
	return r.print(result)
}

func multipartBody(files, forms pairs) (*os.File, string, error) {
	f, err := os.CreateTemp("", "yingce-upload-*")
	if err != nil {
		return nil, "", errors.New("cannot prepare upload")
	}
	w := multipart.NewWriter(f)
	ok := false
	defer func() {
		if !ok {
			_ = f.Close()
			_ = os.Remove(f.Name())
		}
	}()
	for _, pair := range forms {
		key, val, err := splitPair(pair)
		if err != nil {
			return nil, "", err
		}
		if err := w.WriteField(key, val); err != nil {
			return nil, "", err
		}
	}
	for _, pair := range files {
		key, path, err := splitPair(pair)
		if err != nil {
			return nil, "", err
		}
		src, err := os.Open(path)
		if err != nil {
			return nil, "", errors.New("cannot read upload file")
		}
		dst, writeErr := w.CreateFormFile(key, filepath.Base(path))
		if writeErr == nil {
			_, writeErr = io.Copy(dst, src)
		}
		_ = src.Close()
		if writeErr != nil {
			return nil, "", errors.New("cannot prepare multipart upload")
		}
	}
	if err := w.Close(); err != nil {
		return nil, "", err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, "", err
	}
	ok = true
	return f, w.FormDataContentType(), nil
}

func download(path string, body io.Reader) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".yingce-download-*")
	if err != nil {
		return errors.New("cannot create output file")
	}
	defer os.Remove(f.Name())
	_, copyErr := io.Copy(f, body)
	closeErr := f.Close()
	if copyErr != nil || closeErr != nil {
		return errors.New("download incomplete; output file was not replaced")
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return errors.New("cannot save output file")
	}
	return nil
}
