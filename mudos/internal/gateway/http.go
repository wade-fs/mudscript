package gateway

import (
	"encoding/json"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// RegisterHTTPHandlers 註冊 Gateway 的 API、主題資源與靜態網頁路由
func RegisterHTTPHandlers(mux *http.ServeMux, reg WorldRegistry, commonStaticDir string) {
	mux.HandleFunc("/api/worlds", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(reg.List())
	})

	// 動態提供各世界主題資源：/worlds/<world_id>/theme/<file>
	mux.HandleFunc("/worlds/", func(w http.ResponseWriter, r *http.Request) {
		trimmed := strings.TrimPrefix(r.URL.Path, "/worlds/")
		parts := strings.SplitN(trimmed, "/", 3)
		if len(parts) < 3 || parts[1] != "theme" {
			http.NotFound(w, r)
			return
		}
		worldID := parts[0]
		rt, ok := reg.Get(worldID)
		if !ok || rt.ThemeDir() == "" {
			http.NotFound(w, r)
			return
		}
		serveSafeFile(w, r, rt.ThemeDir(), parts[2])
	})

	if commonStaticDir != "" {
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			cleanReq := path.Clean("/" + r.URL.Path)
			relReq := strings.TrimPrefix(cleanReq, "/")
			if relReq == "" {
				relReq = "index.html"
			}
			serveSafeFile(w, r, commonStaticDir, relReq)
		})
	}
}

func serveSafeFile(w http.ResponseWriter, r *http.Request, baseDir, relReq string) {
	cleanBase := filepath.Clean(baseDir)
	cleanRel := strings.TrimPrefix(path.Clean("/"+relReq), "/")
	if cleanRel == "" {
		http.NotFound(w, r)
		return
	}

	candidate := filepath.Join(cleanBase, cleanRel)
	relCheck, err := filepath.Rel(cleanBase, filepath.Clean(candidate))
	if err != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) {
		http.NotFound(w, r)
		return
	}

	info, err := os.Stat(candidate)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if info.IsDir() {
		indexCandidate := filepath.Join(candidate, "index.html")
		if idxInfo, idxErr := os.Stat(indexCandidate); idxErr == nil && !idxInfo.IsDir() {
			http.ServeFile(w, r, indexCandidate)
			return
		}
		http.NotFound(w, r)
		return
	}
	http.ServeFile(w, r, candidate)
}
