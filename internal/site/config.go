package site

import (
	"encoding/json/v2"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
)

// Environment names the supported runtime modes.
type Environment string

const (
	// EnvDevelopment enables text logs and draft article routes.
	EnvDevelopment Environment = "development"
	// EnvProduction enables Cloud Logging JSON, HSTS, and apex redirects.
	EnvProduction Environment = "production"
)

var (
	projectIDPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{4,28}[a-z0-9]$`)
	semverPattern    = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)
)

// ReadServerVersion reads and validates the canonical X.Y.Z version from server.json.
func ReadServerVersion(path string) (string, error) {
	if path == "" {
		path = "server.json"
	}
	clean := filepath.Clean(path)
	root, err := os.OpenRoot(filepath.Dir(clean))
	if err != nil {
		return "", fmt.Errorf("open version directory for %q: %w", path, err)
	}
	defer func() { _ = root.Close() }()
	raw, err := root.ReadFile(filepath.Base(clean))
	if err != nil {
		return "", fmt.Errorf("read %q: %w", path, err)
	}
	var doc struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return "", fmt.Errorf("parse %q: %w", path, err)
	}
	if !semverPattern.MatchString(doc.Version) {
		return "", fmt.Errorf("invalid version %q in %q (want X.Y.Z)", doc.Version, path)
	}
	return doc.Version, nil
}

// Config holds validated process-startup settings.
type Config struct {
	Environment        Environment
	Host               string
	Port               int
	GoogleCloudProject string
}

// Validate checks process-startup settings against the runtime contract.
func (c Config) Validate() error {
	if c.Environment != EnvDevelopment && c.Environment != EnvProduction {
		return fmt.Errorf("invalid ENVIRONMENT %q (want %q, %q)", c.Environment, EnvDevelopment, EnvProduction)
	}
	if _, err := netip.ParseAddr(c.Host); err != nil {
		return fmt.Errorf("invalid HOST %q (want an IP address such as 127.0.0.1 or 0.0.0.0): %w", c.Host, err)
	}
	if c.Port < 1 || c.Port > 65535 {
		return fmt.Errorf("invalid PORT %d (want 1-65535)", c.Port)
	}
	if c.GoogleCloudProject != "" && !projectIDPattern.MatchString(c.GoogleCloudProject) {
		return fmt.Errorf("invalid GOOGLE_CLOUD_PROJECT %q (want a 6-30 character Google Cloud project ID)", c.GoogleCloudProject)
	}
	return nil
}

// LoadConfig parses process environment variables and fails closed on invalid input.
func LoadConfig(getenv func(string) (string, bool)) (Config, error) {
	if getenv == nil {
		getenv = os.LookupEnv
	}
	rawEnv := string(EnvDevelopment)
	if v, ok := getenv("ENVIRONMENT"); ok {
		rawEnv = v
	}

	host := "127.0.0.1"
	if v, ok := getenv("HOST"); ok {
		host = v
	}

	rawPort := "8080"
	if v, ok := getenv("PORT"); ok {
		rawPort = v
	}
	if !isASCIIDigits(rawPort) {
		return Config{}, fmt.Errorf("invalid PORT %q (want an integer from 1 through 65535)", rawPort)
	}
	port, err := strconv.Atoi(rawPort)
	if err != nil {
		return Config{}, fmt.Errorf("invalid PORT %q (want 1-65535)", rawPort)
	}

	project := ""
	if v, ok := getenv("GOOGLE_CLOUD_PROJECT"); ok {
		project = v
	}

	cfg := Config{
		Environment:        Environment(rawEnv),
		Host:               host,
		Port:               port,
		GoogleCloudProject: project,
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func isASCIIDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
