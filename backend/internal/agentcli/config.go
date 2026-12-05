package agentcli

import (
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

type config struct {
	URL    string `json:"url"`
	APIKey string `json:"apiKey"`
	KeyID  string `json:"keyId,omitempty"`
}

func defaultConfigPath() string {
	if value := os.Getenv("YINGCE_CONFIG"); value != "" {
		return value
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "yingce", "config.json")
}

func loadConfig(path string) (config, error) {
	var result config
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return result, nil
	}
	if err != nil {
		return result, errors.New("cannot read CLI config")
	}
	if !info.Mode().IsRegular() || info.Size() > 16<<10 || (runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) {
		return result, errors.New("CLI config must be a regular file readable only by its owner (chmod 600)")
	}
	data, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(data, &result) != nil {
		return config{}, errors.New("invalid CLI config")
	}
	return result, nil
}

func saveConfig(path string, value config) error {
	if path == "" {
		return errors.New("set --config or YINGCE_CONFIG to a writable file")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return errors.New("cannot create CLI config directory")
	}
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".yingce-*")
	if err != nil {
		return errors.New("cannot create CLI config")
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(append(data, '\n')); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		return errors.New("cannot save CLI config")
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return errors.New("cannot replace CLI config")
	}
	return nil
}

func normalizeURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimRight(raw, "/"))
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" || u.RawPath != "" || (u.Path != "" && u.Path != "/api") {
		return "", errors.New("URL must be an origin or an /api base URL, without credentials or query parameters")
	}
	if u.Scheme != "https" {
		ip := net.ParseIP(u.Hostname())
		if u.Scheme != "http" || (u.Hostname() != "localhost" && (ip == nil || !ip.IsLoopback())) {
			return "", errors.New("HTTPS is required except for localhost/loopback development")
		}
	}
	u.Path = "/api"
	return u.String(), nil
}

func validatePath(path string) error {
	u, err := url.Parse(path)
	if err != nil || !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") || u.IsAbs() || u.Host != "" || u.RawQuery != "" || u.Fragment != "" || strings.Contains(path, "\\") {
		return errors.New("use an API path starting with /; pass query parameters with --query")
	}
	for _, segment := range strings.Split(u.Path, "/") {
		if segment == "." || segment == ".." {
			return errors.New("path traversal is not allowed")
		}
	}
	return nil
}
