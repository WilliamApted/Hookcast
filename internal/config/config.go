// Package config owns the single-admin bootstrap file.
//
// On first start we read ADMIN_USERNAME / ADMIN_PASSWORD from the environment,
// hash the password with bcrypt, generate a random session-signing key, and
// write data/config.json. From then on the env vars are ignored: the on-disk
// config is the source of truth.
//
// Runtime-tunable settings (ReplayMinInterval, FailedMaxMB) are also stored
// here so they survive restarts without needing env-var changes. The Settings
// UI page reads and writes these fields via Save().
package config

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"golang.org/x/crypto/bcrypt"
)

// Config is the on-disk shape. Fields marked "runtime-tunable" can be changed
// via the Settings page and are immediately persisted back to disk.
type Config struct {
	AdminUsername string `json:"admin_username"`
	AdminHash     string `json:"admin_hash"`
	SessionKey    string `json:"session_key"` // base64

	// Runtime-tunable — editable via the Settings page.
	ReplayMinInterval int   `json:"replay_min_interval"` // seconds; 0 = no rate limit
	FailedMaxMB       int64 `json:"failed_max_mb"`       // 0 = no file-size limit

	// Not serialised.
	path string
	mu   sync.Mutex
}

// Load reads (or bootstraps) the config in dataDir.
func Load(dataDir string, defaultReplayInterval int, defaultFailedMaxMB int64) (*Config, error) {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, err
	}
	cfgPath := filepath.Join(dataDir, "config.json")

	if data, err := os.ReadFile(cfgPath); err == nil {
		var c Config
		if err := json.Unmarshal(data, &c); err != nil {
			return nil, fmt.Errorf("parse config.json: %w", err)
		}
		if c.AdminUsername == "" || c.AdminHash == "" || c.SessionKey == "" {
			return nil, errors.New("config.json is missing required fields; delete it to re-bootstrap")
		}
		c.path = cfgPath
		// Back-fill settings that weren't present in older config files.
		if c.ReplayMinInterval == 0 {
			c.ReplayMinInterval = defaultReplayInterval
		}
		if c.FailedMaxMB == 0 {
			c.FailedMaxMB = defaultFailedMaxMB
		}
		return &c, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}

	user := envOr("ADMIN_USERNAME", "admin")
	pass := os.Getenv("ADMIN_PASSWORD")
	if pass == "" {
		pass = "admin"
		fmt.Fprintln(os.Stderr, "WARNING: ADMIN_PASSWORD not set; bootstrapping with default 'admin'.")
		fmt.Fprintln(os.Stderr, "         Change it via the UI or by deleting data/config.json after setting ADMIN_PASSWORD.")
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(pass), bcrypt.DefaultCost)
	if err != nil {
		return nil, fmt.Errorf("hash password: %w", err)
	}

	var key [32]byte
	if _, err := rand.Read(key[:]); err != nil {
		return nil, fmt.Errorf("generate session key: %w", err)
	}

	c := &Config{
		AdminUsername:     user,
		AdminHash:         string(hash),
		SessionKey:        base64.StdEncoding.EncodeToString(key[:]),
		ReplayMinInterval: defaultReplayInterval,
		FailedMaxMB:       defaultFailedMaxMB,
		path:              cfgPath,
	}
	if err := c.save(); err != nil {
		return nil, fmt.Errorf("write config.json: %w", err)
	}
	fmt.Fprintf(os.Stderr, "Bootstrapped admin user %q. Sign in to continue.\n", user)
	return c, nil
}

// Save persists the current config to disk. Safe for concurrent use.
func (c *Config) Save() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.save()
}

func (c *Config) save() error {
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(c.path, data, 0o600)
}

// SessionKeyBytes decodes the base64 session key.
func (c *Config) SessionKeyBytes() ([]byte, error) {
	return base64.StdEncoding.DecodeString(c.SessionKey)
}

// VerifyPassword reports whether plain matches the stored hash.
func (c *Config) VerifyPassword(plain string) bool {
	return bcrypt.CompareHashAndPassword([]byte(c.AdminHash), []byte(plain)) == nil
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
