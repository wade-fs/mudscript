package driver

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"mudos/object"
)

func TestDataPathAndLogPathSeparation(t *testing.T) {
	worldDir, commonDir := setupOverlayDirs(t)
	dataDir := filepath.Join(t.TempDir(), "world-data")
	logDir := filepath.Join(t.TempDir(), "world-log")

	writeTestFile(t, filepath.Join(commonDir, "master.c"), `
mixed valid_read(string path, object user, string func) { return 1; }
mixed valid_write(string path, object user, string func) { return 1; }
void create() {}
`)
	writeTestFile(t, filepath.Join(commonDir, "cmds", "io_test.c"), `
int run_io() {
    write_file("/data/state.txt", "saved-in-datapath\n", 1);
    write_file("/log/events.log", "logged-in-logpath\n", 1);
    return 1;
}
string read_saved() { return read_file("/data/state.txt"); }
string read_logged() { return read_file("/log/events.log"); }
`)

	// 將 MudLibPath 與 CommonPath 設為唯讀，確保所有 /data 與 /log 寫入皆不觸碰唯讀層
	if err := os.Chmod(worldDir, 0555); err != nil {
		t.Fatalf("chmod worldDir: %v", err)
	}
	defer os.Chmod(worldDir, 0755)
	if err := os.Chmod(commonDir, 0555); err != nil {
		t.Fatalf("chmod commonDir: %v", err)
	}
	defer os.Chmod(commonDir, 0755)

	d := New(DriverConfig{
		MudLibPath: worldDir,
		CommonPath: commonDir,
		DataPath:   dataDir,
		LogPath:    logDir,
		MasterFile: "/master.c",
	})
	if err := d.Start(); err != nil {
		t.Fatalf("driver start: %v", err)
	}
	defer d.Stop()

	tester, err := d.LoadObject("/cmds/io_test.c")
	if err != nil {
		t.Fatalf("load /cmds/io_test.c: %v", err)
	}
	d.CallFunction(tester, "run_io", nil)

	gotData, err := os.ReadFile(filepath.Join(dataDir, "state.txt"))
	if err != nil || string(gotData) != "saved-in-datapath\n" {
		t.Fatalf("expected DataPath write, got %q err=%v", string(gotData), err)
	}
	gotLog, err := os.ReadFile(filepath.Join(logDir, "events.log"))
	if err != nil || string(gotLog) != "logged-in-logpath\n" {
		t.Fatalf("expected LogPath write, got %q err=%v", string(gotLog), err)
	}

	if res := d.CallFunction(tester, "read_saved", nil).(*object.String).Value; res != "saved-in-datapath\n" {
		t.Fatalf("unexpected read_saved: %q", res)
	}
	if res := d.CallFunction(tester, "read_logged", nil).(*object.String).Value; res != "logged-in-logpath\n" {
		t.Fatalf("unexpected read_logged: %q", res)
	}
	if _, err := os.Stat(filepath.Join(worldDir, "data")); !os.IsNotExist(err) {
		t.Fatalf("expected no data dir created under read-only worldDir, got err=%v", err)
	}
}

func TestMultiDriverInstanceIsolation(t *testing.T) {
	worldA, commonDir := setupOverlayDirs(t)
	worldB := filepath.Join(t.TempDir(), "world-b")
	if err := os.MkdirAll(filepath.Join(worldB, "cmds"), 0755); err != nil {
		t.Fatalf("mkdir worldB: %v", err)
	}
	dataA := filepath.Join(t.TempDir(), "data-a")
	dataB := filepath.Join(t.TempDir(), "data-b")

	writeTestFile(t, filepath.Join(commonDir, "master.c"), `
mixed valid_read(string path, object user, string func) { return 1; }
mixed valid_write(string path, object user, string func) { return 1; }
void create() {}
`)
	writeTestFile(t, filepath.Join(commonDir, "std", "item.c"), `
string label;
void set_label(string s) { label = s; }
string query_label() { return label; }
`)
	writeTestFile(t, filepath.Join(worldA, "cmds", "tag.c"), `
string world_tag() { return "alpha"; }
void write_state(string s) { write_file("/data/world.txt", s, 1); }
string read_state() { return read_file("/data/world.txt"); }
`)
	writeTestFile(t, filepath.Join(worldB, "cmds", "tag.c"), `
string world_tag() { return "beta"; }
void write_state(string s) { write_file("/data/world.txt", s, 1); }
string read_state() { return read_file("/data/world.txt"); }
`)

	dA := New(DriverConfig{MudLibPath: worldA, CommonPath: commonDir, DataPath: dataA, MasterFile: "/master.c"})
	dB := New(DriverConfig{MudLibPath: worldB, CommonPath: commonDir, DataPath: dataB, MasterFile: "/master.c"})
	if err := dA.Start(); err != nil {
		t.Fatalf("start dA: %v", err)
	}
	defer dA.Stop()
	if err := dB.Start(); err != nil {
		t.Fatalf("start dB: %v", err)
	}
	defer dB.Stop()

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		obj, err := dA.LoadObject("/cmds/tag.c")
		if err != nil {
			t.Errorf("dA load tag: %v", err)
			return
		}
		if got := dA.CallFunction(obj, "world_tag", nil).(*object.String).Value; got != "alpha" {
			t.Errorf("dA tag=%q, want alpha", got)
		}
		dA.CallFunction(obj, "write_state", []object.Object{&object.String{Value: "from-A"}})
		clone, err := dA.CloneObject("/std/item.c")
		if err != nil {
			t.Errorf("dA clone: %v", err)
			return
		}
		if !strings.HasSuffix(clone.Filename, "#1") {
			t.Errorf("expected dA independent cloneCounter #1, got %s", clone.Filename)
		}
	}()
	go func() {
		defer wg.Done()
		obj, err := dB.LoadObject("/cmds/tag.c")
		if err != nil {
			t.Errorf("dB load tag: %v", err)
			return
		}
		if got := dB.CallFunction(obj, "world_tag", nil).(*object.String).Value; got != "beta" {
			t.Errorf("dB tag=%q, want beta", got)
		}
		dB.CallFunction(obj, "write_state", []object.Object{&object.String{Value: "from-B"}})
		clone, err := dB.CloneObject("/std/item.c")
		if err != nil {
			t.Errorf("dB clone: %v", err)
			return
		}
		if !strings.HasSuffix(clone.Filename, "#1") {
			t.Errorf("expected dB independent cloneCounter #1, got %s", clone.Filename)
		}
	}()
	wg.Wait()

	if gotA, _ := os.ReadFile(filepath.Join(dataA, "world.txt")); string(gotA) != "from-A" {
		t.Fatalf("dataA corrupted: %q", string(gotA))
	}
	if gotB, _ := os.ReadFile(filepath.Join(dataB, "world.txt")); string(gotB) != "from-B" {
		t.Fatalf("dataB corrupted: %q", string(gotB))
	}
}
