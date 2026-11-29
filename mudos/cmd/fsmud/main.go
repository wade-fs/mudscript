// cmd/webmud/main.go
package main

import (
	"encoding/json"
	"flag"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"mudos"
	"mudos/driver"
	"mudos/internal/p2p"
	"mudos/internal/signaling"
	"mudos/object"
)

func main() {
	hubURL := flag.String("hub", "wss://wade-fs-fsmud-hub.hf.space/ws", "Signaling hub URL (set to 'none' to run in isolation)")
	port := flag.String("port", "8080", "HTTP server port")
	mudlib := flag.String("mudlib", "fsmud", "mudlib directory")
	common := flag.String("common", "", "common mudlib overlay directory (read-only base)")
	dataDir := flag.String("data", "", "writable /data directory (defaults to <mudlib>/data)")
	logDir := flag.String("log", "", "writable /log directory (defaults to <data>/log)")
	master := flag.String("master", "master.c", "Master of world in mudlib directory")
	simul := flag.String("simul", "", "SimulEfun file path (optional, master's get_simul_efun takes precedence)")
	gInclude := flag.String("ginclude", "", "Global include file (e.g. globals.h)")
	legacy := flag.Bool("legacy", false, "Enable legacy mode (strip modifiers, etc.)")
	flag.Parse()

	log.Printf("正在初始化 WebMUD 伺服器 (%s 模式)...", *mudlib)

	resolvedData := *dataDir
	if resolvedData == "" {
		resolvedData = resolveDefaultDataPath(*mudlib)
	}

	// 1. 準備 MUD 引擎配置
	config := driver.DriverConfig{
		MudLibPath:      *mudlib,
		CommonPath:      *common,
		DataPath:        resolvedData,
		LogPath:         *logDir,
		MasterFile:      *master,
		SimulEfunFile:   *simul,
		GlobalInclude:   *gInclude,
		StripModifiers:  *legacy,
		HeartBeatTick:   0,               // 預設關閉，由各物件自行開啟
		CleanUpInterval: 5 * time.Minute, // 5分鐘執行一次 GC
		EmbeddedFS:      mudos.Assets,
	}

	// 針對 legacy 模式的特別調整
	if *legacy {
		config.HeartBeatTick = 2 * time.Second
		config.CleanUpInterval = 15 * time.Minute
		if config.SimulEfunFile == "" {
			config.SimulEfunFile = "/adm/obj/simul_efun.c"
		}
		if config.GlobalInclude == "" {
			config.GlobalInclude = "globals.h"
		}
	}

	// 2. 初始化 MUD 腳本引擎
	d := driver.New(config)

	if err := d.Start(); err != nil {
		log.Fatalf("致命錯誤: %v", err)
	}
	log.Println("MUD 引擎啟動成功！")

	// 4. 初始化 WebSocket 與 P2P 信令中心
	hub := signaling.NewHub(d)
	go hub.Run()

	// 同步玩家名稱至信令中心
	d.OnUsernameUpdate = func(sid, newName string) {
		hub.UpdateClientUsername(sid, newName)
	}

	// 5. P2P 整合核心
	setupP2P(d, hub, *hubURL)

	// 6. 設定 HTTP 與 WebSocket 路由
	http.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		signaling.HandleWS(hub, w, r)
	})

	// 混合模式網頁服務
	setupStaticServer(*mudlib, *common)

	// 7. 啟動 Web 伺服器
	log.Printf("Web 伺服器監聽中 :%s\n", *port)
	err := http.ListenAndServe(":"+*port, nil)
	if err != nil {
		panic(err)
	}
}

func setupP2P(d *driver.Driver, hub *signaling.Hub, hubURL string) {
	// A. 連結 P2P -> MUD (接收訊息)
	d.OnP2PMessage = func(sender, content string) {
		log.Printf("🌌 [P2P] 收到來自 %s 的訊息: %s", sender, content)
		interstellar, err := d.LoadObject("/secure/interstellar_d.c")
		if err == nil && interstellar != nil {
			msgType := "chat"
			if strings.HasPrefix(sender, "SYSTEM") {
				msgType = "system"
			}
			d.CallFunction(interstellar, "receive_p2p_message", []object.Object{
				&object.String{Value: sender},
				&object.String{Value: content},
				&object.String{Value: msgType},
			})
		}
	}

	// B. 連結 MUD -> P2P (發送訊息)
	isRemoteHub := hubURL != "" && hubURL != "none"

	if os.Getenv("SPACE_ID") != "" && strings.Contains(hubURL, os.Getenv("SPACE_ID")) {
		log.Println("ℹ️ 偵測到於雲端 Hub 執行，略過自我 P2P 連線以避免重複訊息。")
		isRemoteHub = false
	}

	if isRemoteHub {
		node := p2p.NewNode(d, hubURL)
		d.P2PSendChat = func(sender, content string) {
			node.SendChat(sender, content)
		}
		node.Start()
		log.Println("🚀 P2P 節點已啟動，連接至:", hubURL)
	} else {
		d.P2PSendChat = func(sender, content string) {
			hub.BroadcastChat(sender, content)
		}
	}
}

func setupStaticServer(mudlib, common string) {
	// 若世界層擁有獨立主題資源 (web/theme/)，掛載於 /theme/
	themeDir := filepath.Join(mudlib, "web", "theme")
	if info, err := os.Stat(themeDir); err == nil && info.IsDir() {
		log.Printf("🎨 [WEB] 掛載世界主題目錄: %s -> /theme/\n", themeDir)
		http.Handle("/theme/", http.StripPrefix("/theme/", http.FileServer(http.Dir(themeDir))))
	}

	worldStatic := filepath.Join(mudlib, "web", "static")
	var staticLayers []string
	if info, err := os.Stat(worldStatic); err == nil && info.IsDir() {
		staticLayers = append(staticLayers, worldStatic)
	}
	if common != "" {
		commonStatic := filepath.Join(common, "web", "static")
		if info, err := os.Stat(commonStatic); err == nil && info.IsDir() {
			staticLayers = append(staticLayers, commonStatic)
		}
	}

	var fallbackHandler http.Handler
	if len(staticLayers) == 0 {
		embedPath := strings.TrimPrefix(filepath.ToSlash(filepath.Join(mudlib, "web", "static")), "/")
		log.Printf("📦 [WEB] 使用內建嵌入網頁檔案: %s\n", embedPath)
		subFS, err := fs.Sub(mudos.Assets, embedPath)
		if err != nil && common != "" {
			commonEmbed := strings.TrimPrefix(filepath.ToSlash(filepath.Join(common, "web", "static")), "/")
			subFS, err = fs.Sub(mudos.Assets, commonEmbed)
		}
		if err != nil {
			log.Printf("⚠️ 無法開啟嵌入網頁目錄: %v，嘗試預設 fsmud\n", err)
			subFS, _ = fs.Sub(mudos.Assets, "fsmud/web/static")
		}
		fallbackHandler = http.FileServer(http.FS(subFS))
	} else {
		log.Printf("🌐 [WEB] 使用疊層磁碟網頁目錄: %v\n", staticLayers)
	}

	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		cleanReq := path.Clean("/" + r.URL.Path)
		relReq := strings.TrimPrefix(cleanReq, "/")
		if relReq == "" {
			relReq = "index.html"
		}

		for _, dir := range staticLayers {
			candidate := filepath.Join(dir, relReq)
			relCheck, relErr := filepath.Rel(filepath.Clean(dir), filepath.Clean(candidate))
			if relErr != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) {
				continue
			}
			if info, err := os.Stat(candidate); err == nil {
				if info.IsDir() {
					indexCandidate := filepath.Join(candidate, "index.html")
					if idxInfo, idxErr := os.Stat(indexCandidate); idxErr == nil && !idxInfo.IsDir() {
						http.ServeFile(w, r, indexCandidate)
						return
					}
					continue
				}
				http.ServeFile(w, r, candidate)
				return
			}
		}

		if fallbackHandler != nil {
			fallbackHandler.ServeHTTP(w, r)
			return
		}
		http.NotFound(w, r)
	})
}

// resolveDefaultDataPath 預設將可寫入的資料目錄放在與 mudlib/ 同層的 data/<world_id>/
func resolveDefaultDataPath(mudlibPath string) string {
	clean := filepath.Clean(mudlibPath)
	base := filepath.Base(clean)
	if base == "" || base == "." || base == "testlib" {
		return ""
	}

	worldID := base
	if raw, err := os.ReadFile(filepath.Join(clean, "manifest.json")); err == nil {
		var mf struct {
			WorldID string `json:"world_id"`
		}
		if json.Unmarshal(raw, &mf) == nil && mf.WorldID != "" {
			worldID = mf.WorldID
		}
	}

	// 若路徑為 .../mudlib/worlds/<world>，data 與 mudlib 同層 (<root>/data/<world_id>)
	parent := filepath.Dir(clean)
	if filepath.Base(parent) == "worlds" {
		mudlibRoot := filepath.Dir(parent)
		if filepath.Base(mudlibRoot) == "mudlib" {
			return filepath.Join(filepath.Dir(mudlibRoot), "data", worldID)
		}
	}
	return filepath.Join("data", worldID)
}
