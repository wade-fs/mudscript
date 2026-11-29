package signaling

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"mudos/internal/gateway"
)

func writeGatewayTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func setupMultiWorldRegistry(t *testing.T) (*gateway.Registry, string) {
	t.Helper()
	root := t.TempDir()
	worldsDir := filepath.Join(root, "worlds")
	commonDir := filepath.Join(root, "common")
	dataDir := filepath.Join(root, "data")

	writeGatewayTestFile(t, filepath.Join(commonDir, "master.c"), `
mixed valid_read(string path, object user, string func) { return 1; }
mixed valid_write(string path, object user, string func) { return 1; }
void create() {}
object connect(string lang) { return clone_object("/std/player.c"); }
`)
	writeGatewayTestFile(t, filepath.Join(commonDir, "std", "object.c"), `void create() {}`)

	for _, w := range []string{"alpha", "beta"} {
		writeGatewayTestFile(t, filepath.Join(worldsDir, w, "manifest.json"), `{"world_id":"`+w+`","name":"`+w+`"}`)
		writeGatewayTestFile(t, filepath.Join(worldsDir, w, "std", "player.c"), `
inherit "/std/object.c";
void logon() { write("LOGON:`+w+`\n"); }
int process_input(string cmd) {
    write_file("/data/user/last_cmd.txt", cmd + "\n", 1);
    write("ECHO:`+w+`:" + cmd + "\n");
    return 1;
}
void net_dead() {
    write_file("/data/user/net_dead.txt", "dead\n", 1);
    destruct(this_object());
}
`)
	}

	reg, err := gateway.LoadWorlds(gateway.Config{
		WorldsDir: worldsDir,
		CommonDir: commonDir,
		DataDir:   dataDir,
	})
	if err != nil {
		t.Fatalf("LoadWorlds: %v", err)
	}
	return reg, dataDir
}

func readUntilType(t *testing.T, conn *websocket.Conn, wantType string) (Message, []Message) {
	t.Helper()
	var seen []Message
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		_ = conn.SetReadDeadline(deadline)
		var msg Message
		if err := conn.ReadJSON(&msg); err != nil {
			t.Fatalf("read ws waiting for %s: %v (seen=%+v)", wantType, err, seen)
		}
		seen = append(seen, msg)
		if msg.Type == wantType {
			return msg, seen
		}
	}
	t.Fatalf("timeout waiting for message type %s", wantType)
	return Message{}, seen
}

func readMudTextContaining(t *testing.T, conn *websocket.Conn, substr string) Message {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		_ = conn.SetReadDeadline(deadline)
		var msg Message
		if err := conn.ReadJSON(&msg); err != nil {
			t.Fatalf("read ws waiting for %q: %v", substr, err)
		}
		if msg.Type == "mud_text" && strings.Contains(msg.Payload, substr) {
			return msg
		}
	}
	t.Fatalf("timeout waiting for mud_text containing %q", substr)
	return Message{}
}

func TestGatewayWSWorldSelectionAndSwitching(t *testing.T) {
	reg, dataDir := setupMultiWorldRegistry(t)
	defer reg.StopAll()

	hub := NewGatewayHub(reg)
	go hub.Run()

	mux := http.NewServeMux()
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		HandleWS(hub, w, r)
	})
	gateway.RegisterHTTPHandlers(mux, reg, "")

	srv := httptest.NewServer(mux)
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws?username=tester"
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial ws: %v", err)
	}
	defer conn.Close()

	readUntilType(t, conn, "welcome")
	lobbyMsg, _ := readUntilType(t, conn, "lobby")
	var lobbyWorlds []gateway.WorldInfo
	if err := json.Unmarshal([]byte(lobbyMsg.Payload), &lobbyWorlds); err != nil || len(lobbyWorlds) != 2 {
		t.Fatalf("unexpected lobby payload: err=%v payload=%q", err, lobbyMsg.Payload)
	}

	// 1. 選擇未知世界 -> 應回傳 world_error 且保持在 Lobby
	if err := conn.WriteJSON(Message{Type: "select_world", WorldID: "missing"}); err != nil {
		t.Fatalf("send invalid select_world: %v", err)
	}
	errMsg, _ := readUntilType(t, conn, "world_error")
	if errMsg.WorldID != "missing" {
		t.Fatalf("expected world_error for missing, got %+v", errMsg)
	}

	// 2. 選擇 alpha 世界
	if err := conn.WriteJSON(Message{Type: "select_world", WorldID: "alpha"}); err != nil {
		t.Fatalf("send select_world alpha: %v", err)
	}
	readUntilType(t, conn, "world_selected")
	readMudTextContaining(t, conn, "LOGON:alpha")

	// 確認 /api/worlds 在線人數更新
	resp, err := http.Get(srv.URL + "/api/worlds")
	if err != nil {
		t.Fatalf("GET /api/worlds: %v", err)
	}
	var infos []gateway.WorldInfo
	_ = json.NewDecoder(resp.Body).Decode(&infos)
	resp.Body.Close()
	if infos[0].OnlineCount != 1 || infos[1].OnlineCount != 0 {
		t.Fatalf("expected alpha=1, beta=0 online, got %+v", infos)
	}

	// 3. 在 alpha 執行指令並寫檔到 data/alpha/user/last_cmd.txt
	if err := conn.WriteJSON(Message{Type: "cmd", Payload: "hello-alpha"}); err != nil {
		t.Fatalf("send cmd alpha: %v", err)
	}
	readMudTextContaining(t, conn, "ECHO:alpha:hello-alpha")

	gotAlpha, err := os.ReadFile(filepath.Join(dataDir, "alpha", "user", "last_cmd.txt"))
	if err != nil || string(gotAlpha) != "hello-alpha\n" {
		t.Fatalf("expected alpha data write, got %q err=%v", string(gotAlpha), err)
	}

	// 4. 離開世界退回 Lobby（不斷開 WebSocket）
	if err := conn.WriteJSON(Message{Type: "leave_world"}); err != nil {
		t.Fatalf("send leave_world: %v", err)
	}
	leftMsg, _ := readUntilType(t, conn, "world_left")
	if leftMsg.WorldID != "alpha" {
		t.Fatalf("expected world_left alpha, got %+v", leftMsg)
	}
	readUntilType(t, conn, "lobby")

	// 5. 同一條連線切換進入 beta 世界
	if err := conn.WriteJSON(Message{Type: "select_world", WorldID: "beta"}); err != nil {
		t.Fatalf("send select_world beta: %v", err)
	}
	readUntilType(t, conn, "world_selected")
	readMudTextContaining(t, conn, "LOGON:beta")

	if err := conn.WriteJSON(Message{Type: "cmd", Payload: "hello-beta"}); err != nil {
		t.Fatalf("send cmd beta: %v", err)
	}
	readMudTextContaining(t, conn, "ECHO:beta:hello-beta")

	gotBeta, err := os.ReadFile(filepath.Join(dataDir, "beta", "user", "last_cmd.txt"))
	if err != nil || string(gotBeta) != "hello-beta\n" {
		t.Fatalf("expected beta data write, got %q err=%v", string(gotBeta), err)
	}

	// 6. 離線退回大廳後再關閉連線，確保所有寫檔在 TempDir 清理前完成
	if err := conn.WriteJSON(Message{Type: "leave_world"}); err != nil {
		t.Fatalf("send leave_world beta: %v", err)
	}
	leftBeta, _ := readUntilType(t, conn, "world_left")
	if leftBeta.WorldID != "beta" {
		t.Fatalf("expected world_left beta, got %+v", leftBeta)
	}
}
