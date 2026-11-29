package gateway

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"mudos/driver"
)

// Config 定義 Multi-World Gateway 的載入與路徑設定
type Config struct {
	WorldsDir       string
	CommonDir       string
	DataDir         string
	LogDir          string
	MasterFile      string
	HeartBeatTick   time.Duration
	CleanUpInterval time.Duration
}

// Registry 管理所有已啟動的世界實例
type Registry struct {
	mu     sync.RWMutex
	worlds map[string]WorldRuntime
	order  []string
}

// NewRegistry 建立空的 Registry（可用於單測或動態註冊）
func NewRegistry() *Registry {
	return &Registry{
		worlds: make(map[string]WorldRuntime),
	}
}

// Register 註冊一個世界實例
func (r *Registry) Register(rt WorldRuntime) error {
	if rt == nil || rt.WorldID() == "" {
		return fmt.Errorf("invalid world runtime")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.worlds[rt.WorldID()]; exists {
		return fmt.Errorf("duplicate world_id: %s", rt.WorldID())
	}
	r.worlds[rt.WorldID()] = rt
	r.order = append(r.order, rt.WorldID())
	sort.Strings(r.order)
	return nil
}

// Get 依 world_id 取得世界實例
func (r *Registry) Get(worldID string) (WorldRuntime, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	rt, ok := r.worlds[worldID]
	return rt, ok
}

// List 回傳所有世界資訊（依 world_id 排序）
func (r *Registry) List() []WorldInfo {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]WorldInfo, 0, len(r.order))
	for _, id := range r.order {
		if rt, ok := r.worlds[id]; ok {
			out = append(out, rt.Info())
		}
	}
	return out
}

// Runtimes 回傳所有世界實例（依 world_id 排序）
func (r *Registry) Runtimes() []WorldRuntime {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]WorldRuntime, 0, len(r.order))
	for _, id := range r.order {
		if rt, ok := r.worlds[id]; ok {
			out = append(out, rt)
		}
	}
	return out
}

// StopAll 停止所有已啟動的世界 Driver
func (r *Registry) StopAll() {
	for _, rt := range r.Runtimes() {
		rt.Stop()
	}
}

// LoadWorlds 掃描 WorldsDir/*/manifest.json，為每個世界建立獨立 Driver 並啟動
func LoadWorlds(cfg Config) (*Registry, error) {
	entries, err := os.ReadDir(cfg.WorldsDir)
	if err != nil {
		return nil, fmt.Errorf("read worlds dir %s: %w", cfg.WorldsDir, err)
	}

	masterFile := cfg.MasterFile
	if masterFile == "" {
		masterFile = "master.c"
	}
	cleanUp := cfg.CleanUpInterval
	if cleanUp == 0 {
		cleanUp = 5 * time.Minute
	}

	reg := NewRegistry()
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dirName := entry.Name()
		if strings.HasPrefix(dirName, "_") || strings.HasPrefix(dirName, ".") {
			continue
		}

		worldDir := filepath.Join(cfg.WorldsDir, dirName)
		manifestPath := filepath.Join(worldDir, "manifest.json")
		raw, err := os.ReadFile(manifestPath)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			reg.StopAll()
			return nil, fmt.Errorf("read %s: %w", manifestPath, err)
		}

		var manifest WorldManifest
		if err := json.Unmarshal(raw, &manifest); err != nil {
			reg.StopAll()
			return nil, fmt.Errorf("parse %s: %w", manifestPath, err)
		}
		if manifest.WorldID == "" {
			manifest.WorldID = dirName
		}

		var dataPath, logPath string
		if cfg.DataDir != "" {
			dataPath = filepath.Join(cfg.DataDir, manifest.WorldID)
		}
		if cfg.LogDir != "" {
			logPath = filepath.Join(cfg.LogDir, manifest.WorldID)
		}

		drv := driver.New(driver.DriverConfig{
			MudLibPath:      worldDir,
			CommonPath:      cfg.CommonDir,
			DataPath:        dataPath,
			LogPath:         logPath,
			MasterFile:      masterFile,
			HeartBeatTick:   cfg.HeartBeatTick,
			CleanUpInterval: cleanUp,
		})

		log.Printf("🌍 啟動世界 [%s] (%s) MudLib=%s Data=%s", manifest.WorldID, manifest.Name, worldDir, dataPath)
		if err := drv.Start(); err != nil {
			reg.StopAll()
			return nil, fmt.Errorf("start world %s: %w", manifest.WorldID, err)
		}

		rt := NewDriverRuntime(manifest, drv, worldDir)
		if err := reg.Register(rt); err != nil {
			rt.Stop()
			reg.StopAll()
			return nil, err
		}
	}

	if len(reg.order) == 0 {
		return nil, fmt.Errorf("no valid worlds found under %s", cfg.WorldsDir)
	}
	return reg, nil
}
