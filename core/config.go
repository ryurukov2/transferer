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
	path := ""
	if dir, err := os.UserConfigDir(); err == nil {
		path = filepath.Join(dir, "transferer", "config.json")
	}
	home, _ := os.UserHomeDir()
	saveDir := home
	if downloads := filepath.Join(home, "Downloads"); isDir(downloads) {
		saveDir = downloads
	}
	return LoadConfigAt(path, home, saveDir)
}

// LoadConfigAt reads the config stored at path ("" keeps it in memory only), using
// sharedDir and saveDir for folders that aren't set yet. Mobile builds use it because
// they have no user config dir.
func LoadConfigAt(path, sharedDir, saveDir string) *Config {
	c := &Config{path: path}
	if path != "" {
		if data, err := os.ReadFile(path); err == nil {
			if err := json.Unmarshal(data, &c.data); err != nil {
				log.Printf("ignoring invalid config %s: %v", path, err)
			}
		}
	}
	if c.data.SharedDir == "" {
		c.data.SharedDir = sharedDir
	}
	if c.data.SaveDir == "" {
		c.data.SaveDir = saveDir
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

// Path is the file the config is saved to ("" when it lives in memory only).
func (c *Config) Path() string { return c.path }
