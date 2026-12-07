// Package gateway provides the shared gRPC transport and credentials for every server.
package gateway

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/zhiylee/ssh-use/internal/paths"
	"gopkg.in/yaml.v3"
)

const Version = 3

type ClientConfig struct {
	Endpoint  string `yaml:"endpoint"`
	CAFile    string `yaml:"ca_file"`
	TokenFile string `yaml:"token_file"`
}

type Credential struct {
	TokenSHA256 string `yaml:"token_sha256"`
	Role        string `yaml:"role"`
}

type AuthConfig struct {
	Clients map[string]Credential `yaml:"clients"`
}

func ReadYAML(file string, dst any) error {
	data, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return fmt.Errorf("%s: expected one YAML document", file)
	}
	return nil
}

func LoadClient(file string) (ClientConfig, error) {
	var cfg ClientConfig
	file = paths.ExpandHome(file)
	if err := ReadYAML(file, &cfg); err != nil {
		return cfg, err
	}
	if err := ValidateEndpoint(cfg.Endpoint); err != nil {
		return cfg, err
	}
	if cfg.TokenFile == "" {
		return cfg, fmt.Errorf("token_file is required")
	}
	for _, value := range []*string{&cfg.CAFile, &cfg.TokenFile} {
		if *value == "" {
			continue
		}
		*value = paths.ExpandHome(*value)
		if !filepath.IsAbs(*value) {
			*value = filepath.Join(filepath.Dir(file), *value)
		}
	}
	return cfg, nil
}

func ValidateEndpoint(endpoint string) error {
	if strings.HasPrefix(endpoint, "unix://") {
		if !filepath.IsAbs(strings.TrimPrefix(endpoint, "unix://")) {
			return fmt.Errorf("Unix endpoint must be unix:///absolute/path")
		}
		return nil
	}
	host, port, err := net.SplitHostPort(endpoint)
	if err != nil {
		return fmt.Errorf("endpoint must be host:port or unix:///absolute/path: %w", err)
	}
	n, err := strconv.Atoi(port)
	if host == "" || err != nil || n < 1 || n > 65535 {
		return fmt.Errorf("endpoint requires a hostname and port between 1 and 65535")
	}
	return nil
}

func LoadAuth(file string) (*AuthConfig, error) {
	var cfg AuthConfig
	if err := ReadYAML(file, &cfg); err != nil {
		return nil, err
	}
	if len(cfg.Clients) == 0 {
		return nil, fmt.Errorf("auth file must contain at least one client")
	}
	seen := map[string]bool{}
	for name, cred := range cfg.Clients {
		digest, err := hex.DecodeString(cred.TokenSHA256)
		if strings.TrimSpace(name) == "" || strings.ContainsAny(name, "\r\n\x00") || err != nil || len(digest) != sha256.Size {
			return nil, fmt.Errorf("invalid client identity or token hash for %q", name)
		}
		if cred.Role != "admin" && cred.Role != "agent" {
			return nil, fmt.Errorf("invalid role for %q: use admin or agent", name)
		}
		key := string(digest)
		if seen[key] {
			return nil, fmt.Errorf("client tokens must be unique")
		}
		seen[key] = true
	}
	return &cfg, nil
}

func (a *AuthConfig) Authenticate(token string) (name, role string) {
	digest := sha256.Sum256([]byte(token))
	for id, cred := range a.Clients {
		expected, _ := hex.DecodeString(cred.TokenSHA256)
		if subtle.ConstantTimeCompare(digest[:], expected) == 1 {
			return id, cred.Role
		}
	}
	return "", ""
}
