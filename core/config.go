package core

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"sync"
)

// Config holds user settings that persist between launches.
type Config struct {
	mu   sync.RWMutex
	path string
	data configData
}

type configData struct {
	SharedDir string `json:"sharedDir"`
	SaveDir   string `json:"saveDir"`
	// AllowUploads lets clients send files into the shared folder (off unless enabled).
	AllowUploads bool `json:"allowUploads"`
	// RequirePairing makes clients enter a code shown on the server (off unless enabled).
	RequirePairing bool `json:"requirePairing"`
}

// LoadConfig reads the config from the user config dir, defaulting both folders
// to the home folder (or ~/Downloads for saving, if it exists).
func LoadConfig() *Config {
	c := &Config{}
	if dir, err := os.UserConfigDir(); err == nil {
		c.path = filepath.Join(dir, "transferer", "config.json")
		if data, err := os.ReadFile(c.path); err == nil {
			if err := json.Unmarshal(data, &c.data); err != nil {
				log.Printf("ignoring invalid config %s: %v", c.path, err)
			}
		}
	}

	home, _ := os.UserHomeDir()
	if c.data.SharedDir == "" {
		c.data.SharedDir = home
	}
	if c.data.SaveDir == "" {
		c.data.SaveDir = home
		if downloads := filepath.Join(home, "Downloads"); isDir(downloads) {
			c.data.SaveDir = downloads
		}
	}
	return c
}

func (c *Config) SharedDir() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.data.SharedDir
}

func (c *Config) SaveDir() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.data.SaveDir
}

func (c *Config) SetSharedDir(dir string) error {
	c.mu.Lock()
	c.data.SharedDir = dir
	c.mu.Unlock()
	return c.save()
}

func (c *Config) SetSaveDir(dir string) error {
	c.mu.Lock()
	c.data.SaveDir = dir
	c.mu.Unlock()
	return c.save()
}

func (c *Config) AllowUploads() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.data.AllowUploads
}

func (c *Config) SetAllowUploads(on bool) error {
	c.mu.Lock()
	c.data.AllowUploads = on
	c.mu.Unlock()
	return c.save()
}

func (c *Config) RequirePairing() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.data.RequirePairing
}

func (c *Config) SetRequirePairing(on bool) error {
	c.mu.Lock()
	c.data.RequirePairing = on
	c.mu.Unlock()
	return c.save()
}

func (c *Config) save() error {
	if c.path == "" {
		return nil
	}
	c.mu.RLock()
	data, err := json.MarshalIndent(c.data, "", "  ")
	c.mu.RUnlock()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(c.path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(c.path, data, 0o644)
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}
