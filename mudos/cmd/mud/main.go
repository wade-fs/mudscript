// cmd/mud/main.go - MudScript Multi-World Gateway
package main

import (
	"flag"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"mudos/internal/gateway"
	"mudos/internal/p2p"
	"mudos/internal/signaling"
)

func main() {
	hubURL := flag.String("hub", "none", "Signaling hub URL (set to 'none' to run without remote hub)")
	port := flag.String("port", "8080", "HTTP server port")
	worldsDir := flag.String("worlds", "mudlib/worlds", "directory containing world subdirectories")
	commonDir := flag.String("common", "mudlib/common", "common mudlib overlay directory (read-only base)")
	dataDir := flag.String("data", "data", "root writable data directory (per-world data stored under <data>/<world_id>)")
	logDir := flag.String("log", "", "root writable log directory (defaults to <data>/<world_id>/log)")
	master := flag.String("master", "master.c", "master object path inside each world")
	staticDir := flag.String("static", "", "unified static web directory (defaults to <common>/web/static)")
	flag.Parse()

	log.Printf("🌐 正在啟動 MudScript Multi-World Gateway (worlds=%s, common=%s, data=%s)...", *worldsDir, *commonDir, *dataDir)

	reg, err := gateway.LoadWorlds(gateway.Config{
		WorldsDir:       *worldsDir,
		CommonDir:       *commonDir,
		DataDir:         *dataDir,
		LogDir:          *logDir,
		MasterFile:      *master,
		CleanUpInterval: 5 * time.Minute,
	})
	if err != nil {
		log.Fatalf("❌ 無法啟動世界註冊表: %v", err)
	}
	defer reg.StopAll()

	hub := signaling.NewGatewayHub(reg)
	go hub.Run()

	setupGatewayP2P(reg, hub, *hubURL)

	resolvedStatic := *staticDir
	if resolvedStatic == "" && *commonDir != "" {
		resolvedStatic = filepath.Join(*commonDir, "web", "static")
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		signaling.HandleWS(hub, w, r)
	})
	gateway.RegisterHTTPHandlers(mux, reg, resolvedStatic)

	log.Printf("🚀 Multi-World Gateway 就緒，已載入 %d 個世界，監聽 :%s", len(reg.List()), *port)
	if err := http.ListenAndServe(":"+*port, mux); err != nil {
		log.Fatalf("❌ HTTP 伺服器失敗: %v", err)
	}
}

func setupGatewayP2P(reg *gateway.Registry, hub *signaling.Hub, hubURL string) {
	runtimes := reg.Runtimes()
	if len(runtimes) == 0 {
		return
	}

	isRemoteHub := hubURL != "" && hubURL != "none"
	if os.Getenv("SPACE_ID") != "" && strings.Contains(hubURL, os.Getenv("SPACE_ID")) {
		log.Println("ℹ️ 偵測到於雲端 Hub 執行，略過自我 P2P 連線以避免重複訊息。")
		isRemoteHub = false
	}

	var sendChat func(sender, content string)
	if isRemoteHub {
		primaryDrv := runtimes[0].Driver()
		node := p2p.NewNode(primaryDrv, hubURL)
		sendChat = func(sender, content string) {
			node.SendChat(sender, content)
		}
		node.Start()
		log.Println("🚀 Gateway P2P 節點已啟動，連接至:", hubURL)
	} else {
		sendChat = func(sender, content string) {
			hub.BroadcastChat(sender, content)
		}
	}

	for _, rt := range runtimes {
		if drv := rt.Driver(); drv != nil {
			drv.P2PSendChat = sendChat
			drv.OnP2PMessage = func(sender, content string) {
				rt.ReceiveP2PMessage(sender, content)
			}
		}
	}
}
