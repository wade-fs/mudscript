package gateway

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func setupTestWorlds(t *testing.T) (worldsDir, commonDir, dataDir string) {
	t.Helper()
	root := t.TempDir()
	worldsDir = filepath.Join(root, "worlds")
	commonDir = filepath.Join(root, "common")
	dataDir = filepath.Join(root, "data")

	writeFile(t, filepath.Join(commonDir, "master.c"), `
mixed valid_read(string path, object user, string func) { return 1; }
mixed valid_write(string path, object user, string func) { return 1; }
void create() {}
object connect(string lang) { return clone_object("/std/player.c"); }
`)
	writeFile(t, filepath.Join(commonDir, "std", "player.c"), `
void logon() { write("LOGON:" + query_world_name() + "\n"); }
string query_world_name() { return "common"; }
int process_input(string cmd) {
    write_file("/data/user/last_cmd.txt", cmd + "\n", 1);
    write("ECHO:" + query_world_name() + ":" + cmd + "\n");
    return 1;
}
void net_dead() {
    write_file("/data/user/net_dead.txt", "dead\n", 1);
    destruct(this_object());
}
`)
	writeFile(t, filepath.Join(commonDir, "web", "static", "index.html"), `<html>lobby</html>`)

	// _template 應被 LoadWorlds 自動忽略
	writeFile(t, filepath.Join(worldsDir, "_template", "manifest.json"), `{"world_id":"_template","name":"Template"}`)

	// World Alpha
	writeFile(t, filepath.Join(worldsDir, "alpha", "manifest.json"), `{
  "world_id": "alpha",
  "name": "Alpha World",
  "name_en": "ALPHA",
  "rating": "general",
  "features": {"quest": true}
}`)
	writeFile(t, filepath.Join(worldsDir, "alpha", "std", "player.c"), `
inherit "/std/object.c";
void logon() { write("LOGON:alpha\n"); }
int process_input(string cmd) {
    write_file("/data/user/last_cmd.txt", cmd + "\n", 1);
    write("ECHO:alpha:" + cmd + "\n");
    return 1;
}
void net_dead() {
    write_file("/data/user/net_dead.txt", "dead\n", 1);
    destruct(this_object());
}
`)
	writeFile(t, filepath.Join(worldsDir, "alpha", "web", "theme", "theme.css"), `body { color: #111; }`)

	// World Beta
	writeFile(t, filepath.Join(worldsDir, "beta", "manifest.json"), `{
  "world_id": "beta",
  "name": "Beta World",
  "name_en": "BETA",
  "rating": "general"
}`)
	writeFile(t, filepath.Join(worldsDir, "beta", "std", "player.c"), `
void logon() { write("LOGON:beta\n"); }
int process_input(string cmd) {
    write_file("/data/user/last_cmd.txt", cmd + "\n", 1);
    write("ECHO:beta:" + cmd + "\n");
    return 1;
}
void net_dead() {
    destruct(this_object());
}
`)
	writeFile(t, filepath.Join(commonDir, "std", "object.c"), `void create() {}`)
	return worldsDir, commonDir, dataDir
}

func TestLoadWorldsAndHTTPHandlers(t *testing.T) {
	worldsDir, commonDir, dataDir := setupTestWorlds(t)

	reg, err := LoadWorlds(Config{
		WorldsDir: worldsDir,
		CommonDir: commonDir,
		DataDir:   dataDir,
	})
	if err != nil {
		t.Fatalf("LoadWorlds: %v", err)
	}
	defer reg.StopAll()

	list := reg.List()
	if len(list) != 2 {
		t.Fatalf("expected 2 worlds (ignoring _template), got %d: %+v", len(list), list)
	}
	if list[0].WorldID != "alpha" || !list[0].HasTheme || list[1].WorldID != "beta" || list[1].HasTheme {
		t.Fatalf("unexpected world list: %+v", list)
	}

	mux := http.NewServeMux()
	RegisterHTTPHandlers(mux, reg, filepath.Join(commonDir, "web", "static"))

	// GET /api/worlds
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/worlds", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/worlds status=%d", rec.Code)
	}
	var got []WorldInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || len(got) != 2 {
		t.Fatalf("decode /api/worlds: err=%v got=%+v", err, got)
	}

	// GET /worlds/alpha/theme/theme.css
	recTheme := httptest.NewRecorder()
	mux.ServeHTTP(recTheme, httptest.NewRequest(http.MethodGet, "/worlds/alpha/theme/theme.css", nil))
	if recTheme.Code != http.StatusOK || recTheme.Body.String() != "body { color: #111; }" {
		t.Fatalf("GET theme status=%d body=%q", recTheme.Code, recTheme.Body.String())
	}

	// Path traversal blocked
	recTrav := httptest.NewRecorder()
	serveSafeFile(recTrav, httptest.NewRequest(http.MethodGet, "/worlds/alpha/theme/../../manifest.json", nil), filepath.Join(worldsDir, "alpha", "web", "theme"), "../../manifest.json")
	if recTrav.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on traversal, got %d", recTrav.Code)
	}

	// GET /
	recRoot := httptest.NewRecorder()
	mux.ServeHTTP(recRoot, httptest.NewRequest(http.MethodGet, "/", nil))
	if recRoot.Code != http.StatusOK || recRoot.Body.String() != "<html>lobby</html>" {
		t.Fatalf("GET / status=%d body=%q", recRoot.Code, recRoot.Body.String())
	}
}

func TestDriverRuntimePanicRecovery(t *testing.T) {
	rt := NewDriverRuntime(WorldManifest{WorldID: "panic-test"}, nil, "")
	if panicked := rt.safeRun("testPanic", func() {
		panic("boom")
	}); !panicked {
		t.Fatalf("expected safeRun to catch panic and report panicked=true")
	}
}

func TestLoadRealMudlibWorldsSimultaneously(t *testing.T) {
	worldsDir := filepath.Join("..", "..", "..", "mudlib", "worlds")
	commonDir := filepath.Join("..", "..", "..", "mudlib", "common")
	if _, err := os.Stat(worldsDir); os.IsNotExist(err) {
		t.Skip("mudlib/worlds not present")
	}

	dataDir := t.TempDir()
	reg, err := LoadWorlds(Config{
		WorldsDir: worldsDir,
		CommonDir: commonDir,
		DataDir:   dataDir,
	})
	if err != nil {
		t.Fatalf("LoadWorlds(real mudlib): %v", err)
	}
	defer reg.StopAll()

	if _, ok := reg.Get("forgotten-space"); !ok {
		t.Fatalf("expected forgotten-space world loaded")
	}
	if _, ok := reg.Get("fsmud"); !ok {
		t.Fatalf("expected fsmud world loaded")
	}
}
