package agentcli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const maxJSONBytes = 32 << 20

type client struct {
	base string
	key  string
	http *http.Client
}

type cliError struct {
	Kind   string `json:"error"`
	Status int    `json:"status,omitempty"`
	Code   int    `json:"code,omitempty"`
	Reason string `json:"reason,omitempty"`
	Msg    string `json:"message"`
}

func (e *cliError) Error() string { return e.Msg }

func newClient(base, key string, timeout time.Duration) *client {
	return &client{base: base, key: key, http: &http.Client{Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}}
}

func (c *client) request(ctx context.Context, method, path string, query url.Values, body io.Reader, contentType string, authenticated bool, extra ...http.Header) (*http.Response, error) {
	if err := validatePath(path); err != nil {
		return nil, err
	}
	if authenticated && c.key == "" && c.http.Jar == nil {
		return nil, errors.New("set YINGCE_API_KEY or run yingce auth login / auth set-key")
	}
	target := c.base + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return nil, errors.New("cannot build API request")
	}
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("User-Agent", "yingce-cli/1")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if authenticated && c.key != "" {
		req.Header.Set("Authorization", "Bearer "+c.key)
	}
	for _, headers := range extra {
		for name, values := range headers {
			for _, value := range values {
				req.Header.Add(name, value)
			}
		}
	}
	resp, err := c.http.Do(req)
	if err != nil {
		// Transport errors can include URLs; do not print credentials or query values.
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("API connection failed or timed out; request was not retried")
	}
	return resp, nil
}

func readLimited(r io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxJSONBytes+1))
	if err != nil {
		return nil, errors.New("cannot read API response; request was not retried")
	}
	if len(data) > maxJSONBytes {
		return nil, errors.New("response exceeds 32 MiB; use --output for a download")
	}
	return data, nil
}

func decodeResponse(resp *http.Response) (json.RawMessage, error) {
	defer resp.Body.Close()
	data, err := readLimited(resp.Body)
	if err != nil {
		return nil, err
	}
	var envelope struct {
		Code   *int            `json:"code"`
		Data   json.RawMessage `json:"data"`
		Msg    string          `json:"msg"`
		Reason string          `json:"reason"`
	}
	parsed := json.Unmarshal(data, &envelope) == nil && envelope.Code != nil
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || (parsed && *envelope.Code != 0) {
		failure := &cliError{Kind: "api_error", Status: resp.StatusCode, Msg: fmt.Sprintf("API request failed (HTTP %d)", resp.StatusCode)}
		if parsed {
			failure.Code, failure.Reason = *envelope.Code, envelope.Reason
			if envelope.Msg != "" {
				failure.Msg = envelope.Msg
			}
		}
		return nil, failure
	}
	if !parsed {
		return nil, errors.New("expected a business JSON envelope; use --output for binary responses or --stream for SSE")
	}
	if len(envelope.Data) == 0 {
		return json.RawMessage("null"), nil
	}
	return envelope.Data, nil
}

func (c *client) json(ctx context.Context, method, path string, payload any, authenticated bool) (json.RawMessage, error) {
	var body io.Reader
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		body = strings.NewReader(string(data))
	}
	resp, err := c.request(ctx, method, path, nil, body, "application/json", authenticated)
	if err != nil {
		return nil, err
	}
	return decodeResponse(resp)
}
