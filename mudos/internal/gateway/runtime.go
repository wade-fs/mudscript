package gateway

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime/debug"

	"mudos/driver"
	"mudos/object"
)

// WorldManifest 對應 mudlib/worlds/<world_id>/manifest.json 的世界描述
type WorldManifest struct {
	WorldID       string                       `json:"world_id"`
	MudlibID      string                       `json:"mudlib_id,omitempty"`
	Name          string                       `json:"name"`
	NameEN        string                       `json:"name_en,omitempty"`
	Description   string                       `json:"description,omitempty"`
	StartRoom     string                       `json:"start_room,omitempty"`
	Rating        string                       `json:"rating,omitempty"`
	Features      map[string]bool              `json:"features,omitempty"`
	I18nOverrides map[string]map[string]string `json:"i18n_overrides,omitempty"`
}

// WorldInfo 對外公開的世界資訊與即時狀態（供 /api/worlds 回傳）
type WorldInfo struct {
	WorldID       string                       `json:"world_id"`
	MudlibID      string                       `json:"mudlib_id,omitempty"`
	Name          string                       `json:"name"`
	NameEN        string                       `json:"name_en,omitempty"`
	Description   string                       `json:"description,omitempty"`
	Rating        string                       `json:"rating,omitempty"`
	Features      map[string]bool              `json:"features,omitempty"`
	I18nOverrides map[string]map[string]string `json:"i18n_overrides,omitempty"`
	OnlineCount   int                          `json:"online_count"`
	HasTheme      bool                         `json:"has_theme"`
}

// WorldRuntime 抽象單一世界的執行期介面，隔離 Gateway 與底層 Driver 實作
type WorldRuntime interface {
	WorldID() string
	Manifest() WorldManifest
	Info() WorldInfo
	ThemeDir() string
	AttachSession(sessionID, username, lang string, onOutput func(string), onAttached func()) (*driver.PlayerConnection, error)
	DetachSession(pConn *driver.PlayerConnection)
	ProcessCommand(pConn *driver.PlayerConnection, input string)
	SaveWebFile(pConn *driver.PlayerConnection, path, content string) (compileOK bool, resolvedPath string, errMsg string)
	CloseEditor(pConn *driver.PlayerConnection)
	ReceiveP2PMessage(sender, content string)
	SetCallbacks(onUsernameUpdate func(sid, newName string), onDisconnect func(sid string), onP2P func(sender, content string))
	Driver() *driver.Driver
	Stop()
}

// WorldRegistry 提供依 world_id 查詢與列舉可用世界的能力
type WorldRegistry interface {
	Get(worldID string) (WorldRuntime, bool)
	List() []WorldInfo
}

// DriverRuntime 將 *driver.Driver 包裝為具備 panic 隔離的 WorldRuntime
type DriverRuntime struct {
	manifest WorldManifest
	driver   *driver.Driver
	themeDir string
}

// NewDriverRuntime 建立以 Go Driver 執行的世界實例包裝器
func NewDriverRuntime(manifest WorldManifest, d *driver.Driver, worldDir string) *DriverRuntime {
	themeDir := ""
	if worldDir != "" {
		candidate := filepath.Join(worldDir, "web", "theme")
		if info, err := os.Stat(candidate); err == nil && info.IsDir() {
			themeDir = candidate
		}
	}
	return &DriverRuntime{
		manifest: manifest,
		driver:   d,
		themeDir: themeDir,
	}
}

func (r *DriverRuntime) WorldID() string         { return r.manifest.WorldID }
func (r *DriverRuntime) Manifest() WorldManifest { return r.manifest }
func (r *DriverRuntime) ThemeDir() string        { return r.themeDir }
func (r *DriverRuntime) Driver() *driver.Driver  { return r.driver }

func (r *DriverRuntime) Info() WorldInfo {
	online := 0
	if r.driver != nil {
		online = r.driver.OnlineCount()
	}
	return WorldInfo{
		WorldID:       r.manifest.WorldID,
		MudlibID:      r.manifest.MudlibID,
		Name:          r.manifest.Name,
		NameEN:        r.manifest.NameEN,
		Description:   r.manifest.Description,
		Rating:        r.manifest.Rating,
		Features:      r.manifest.Features,
		I18nOverrides: r.manifest.I18nOverrides,
		OnlineCount:   online,
		HasTheme:      r.themeDir != "",
	}
}

func (r *DriverRuntime) safeRun(op string, fn func()) (panicked bool) {
	defer func() {
		if rec := recover(); rec != nil {
			panicked = true
			log.Printf("🛡️ [Gateway:%s] recovered panic in %s: %v\n%s", r.manifest.WorldID, op, rec, string(debug.Stack()))
		}
	}()
	fn()
	return false
}

func (r *DriverRuntime) AttachSession(sessionID, username, lang string, onOutput func(string), onAttached func()) (*driver.PlayerConnection, error) {
	if r.driver == nil {
		return nil, fmt.Errorf("world %s driver is not initialized", r.manifest.WorldID)
	}

	pConn := driver.NewPlayerConnection(nil, nil)
	pConn.SessionID = sessionID
	pConn.Username = username
	pConn.OutputCallback = func(mudText string) {
		defer func() { recover() }()
		if pConn.IsActive && onOutput != nil {
			onOutput(mudText)
		}
	}

	var userObj *object.LPCObject
	if r.safeRun("AttachSession", func() {
		userObj = r.driver.AcceptConnection(pConn, lang)
		if userObj != nil {
			pConn.Object = userObj
			r.driver.RegisterInteractive(userObj, pConn)
			if onAttached != nil {
				onAttached()
			}
			r.driver.RunCommand(pConn, userObj, "logon", nil)
		}
	}) {
		pConn.IsActive = false
		pConn.OutputCallback = nil
		return nil, fmt.Errorf("world %s panicked while attaching session", r.manifest.WorldID)
	}

	if userObj == nil {
		pConn.IsActive = false
		pConn.OutputCallback = nil
		return nil, fmt.Errorf("world %s rejected connection", r.manifest.WorldID)
	}
	return pConn, nil
}

func (r *DriverRuntime) DetachSession(pConn *driver.PlayerConnection) {
	if r.driver == nil || pConn == nil {
		return
	}
	r.safeRun("DetachSession", func() {
		pConn.IsActive = false
		obj := pConn.Object
		pConn.Object = nil
		pConn.OutputCallback = nil
		if obj != nil {
			r.driver.RunCommand(pConn, obj, "net_dead", nil)
			r.driver.UnregisterInteractive(obj)
		}
	})
}

func (r *DriverRuntime) ProcessCommand(pConn *driver.PlayerConnection, input string) {
	if r.driver == nil || pConn == nil {
		return
	}
	r.safeRun("ProcessCommand", func() {
		r.driver.ProcessCommand(pConn, input)
	})
}

func (r *DriverRuntime) SaveWebFile(pConn *driver.PlayerConnection, path, content string) (bool, string, string) {
	if r.driver == nil || pConn == nil || pConn.Object == nil {
		return false, "", "session not attached"
	}

	var compileOK bool
	var resolvedPath string
	var errMsg string

	if r.safeRun("SaveWebFile", func() {
		obj := pConn.Object
		resolvedPath = r.driver.ResolvePath(obj.Filename, path)
		allowed, permErr := r.driver.CheckWritePermission(obj, resolvedPath, "save_web_file")
		if !allowed {
			r.driver.TellObject(obj, "❌ 存檔失敗："+permErr+"\n")
			errMsg = permErr
			return
		}

		fullPath, err := r.driver.ResolveWritePath(resolvedPath)
		if err != nil {
			r.driver.TellObject(obj, "❌ 存檔失敗："+err.Error()+"\n")
			errMsg = err.Error()
			return
		}
		if err := os.MkdirAll(filepath.Dir(fullPath), 0755); err != nil {
			r.driver.TellObject(obj, "❌ 存檔失敗：無法建立目錄\n")
			errMsg = err.Error()
			return
		}
		if err := os.WriteFile(fullPath, []byte(content), 0644); err != nil {
			r.driver.TellObject(obj, "❌ 存檔失敗："+err.Error()+"\n")
			errMsg = err.Error()
			return
		}

		r.driver.TellObject(obj, "✅ 檔案 "+resolvedPath+" 已儲存。\n")

		if ob := r.driver.FindObject(resolvedPath); ob != nil {
			r.driver.DestructObject(ob)
		}
		if _, err := r.driver.LoadObject(resolvedPath); err != nil {
			errMsg = err.Error()
			r.driver.TellObject(obj, "❌ 編譯失敗："+errMsg+"\n")
			return
		}

		compileOK = true
		r.driver.TellObject(obj, "✅ 編譯成功。\n")
	}) {
		return false, resolvedPath, "internal panic during save"
	}

	return compileOK, resolvedPath, errMsg
}

func (r *DriverRuntime) CloseEditor(pConn *driver.PlayerConnection) {
	if r.driver == nil || pConn == nil || pConn.Object == nil {
		return
	}
	r.safeRun("CloseEditor", func() {
		r.driver.CallFunction(pConn.Object, "cleanup_editor", nil)
	})
}

func (r *DriverRuntime) ReceiveP2PMessage(sender, content string) {
	if r.driver == nil {
		return
	}
	r.safeRun("ReceiveP2PMessage", func() {
		interstellar, err := r.driver.LoadObject("/secure/interstellar_d.c")
		if err != nil || interstellar == nil {
			return
		}
		msgType := "chat"
		if len(sender) >= 6 && sender[:6] == "SYSTEM" {
			msgType = "system"
		}
		r.driver.CallFunction(interstellar, "receive_p2p_message", []object.Object{
			&object.String{Value: sender},
			&object.String{Value: content},
			&object.String{Value: msgType},
		})
	})
}

func (r *DriverRuntime) SetCallbacks(onUsernameUpdate func(sid, newName string), onDisconnect func(sid string), onP2P func(sender, content string)) {
	if r.driver == nil {
		return
	}
	r.driver.OnUsernameUpdate = onUsernameUpdate
	r.driver.OnDisconnect = onDisconnect
	r.driver.OnP2PMessage = onP2P
}

func (r *DriverRuntime) Stop() {
	if r.driver != nil {
		r.driver.Stop()
	}
}
