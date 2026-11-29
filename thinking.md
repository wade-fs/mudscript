# MudScript 多世界平台與聯邦網路架構藍圖

> 文件版本：v0.3（Implementation Blueprint）  
> 文件狀態：以現有程式碼為基準之實作藍圖  
> 核心概念：Go Driver、Overlay MUDlib（`common` + `worlds/*`）、單一入口多世界 Gateway、DataPath 分離、Federation Hub

---

# 1. 專案定位與設計原則

MudScript 是一套 **Web 優先、多世界共存、可聯邦互通** 的 MUD 平台。

本版藍圖從早期的概念提案收斂為**可直接指導實作的架構**：保留原本去中心化、世界各自獨立的核心理念，並對齊目前已落地的 `mudlib/common/` + `mudlib/worlds/*` 結構與 k8s 部署限制。

## 1.1 核心原則

1. **單一入口、多世界共存**：玩家透過同一個入口（如 `https://mud.1li.tw`）選擇要進入的世界（`forgotten-space`、`fsmud` 或未來新增的世界）。
2. **程式碼與運行資料分離**：`mudlib/`（`common/` + `worlds/*`）全面唯讀化；所有玩家與世界運行狀態統一落在 `data/<world_id>/...`，對應單一 PVC（`/app/data`）。
3. **共用核心、獨立世界**：`mudlib/common/` 提供共用語言與世界無關機制；各世界在 `mudlib/worlds/<world_id>/` 擁有獨立的房間、NPC、任務、規則與數值體系。
4. **各世界資料嚴格隔離**：即使在同一台伺服器上線，玩家資料仍分開儲存（如 `data/forgotten-space/user/` 與 `data/fsmud/user/`），不共用背包、裝備與屬性。
5. **去中心化 Hub、人人平等**：Hub 只是帶有完整 MUDlib 的普通節點兼信令中繼（Relay），不是統管一切的中央權威；任何人皆可自架 Hub。
6. **不信任未驗證遠端輸入**：全面淘汰未經授權的遠端 LPC 寫檔載入與任意指令執行（延續 Stage 0 安全基線）。

---

# 2. 已落地的現況盤點（As-Is）

在規劃下一步改造前，以下模組與路徑已經存在於工作目錄中：

## 2.1 Go Driver 與網路層
- **入口程式**：`cmd/fsmud/main.go`
  - 支援 `-mudlib`、`-common`、`-master`、`-simul`、`-ginclude`、`-legacy`、`--port`、`--hub`
  - `setupStaticServer` 支援疊層靜態網頁目錄（`mudlib/web/static` → `common/web/static` → `EmbeddedFS`）與 `/theme/` 掛載
- **執行核心**：`driver/driver.go`、`driver/file.go`、`driver/utils.go`
  - `Driver` 物件本身幾乎已實例隔離（唯一全域可變狀態為 `driver/utils.go` 的 `cloneCounter`）
  - `driver/file.go` 已實作雙層 Overlay VFS：`ReadLayers()` 依序讀取 `MudLibPath` → `CommonPath` → `EmbeddedFS`
- **信令與 P2P**：`internal/signaling/{hub.go,client.go,message.go}`、`internal/p2p/node.go`
  - `signaling.Hub` 透過 `/ws` 管理一般玩家與 `p2p=true` 節點
  - `p2p.Node` 目前以純文字/基礎 JSON 透過 `hubURL` 進行 `chat` 轉發與 WebRTC signaling

## 2.2 `mudlib/` 雙層結構
- **共用基底層（唯讀）**：`mudlib/common/`
  - `master.c`：World-agnostic Master Object，讀取 `/manifest.json` 並依序載入共用 daemon，若世界提供 `/daemon/world_init_d.c` 則自動啟動
  - `secure/`：`valid.c`、`system_d.c`、`simul_efun.c`、`command_d.c`、`language_d.c`、`channel_d.c`、`social_d.c`、`nature_d.c`、`quest_d.c`
  - `daemon/`：`schema_d.c`、`world_state_d.c`、`phase_d.c`、`quest_engine_d.c`、`room_factory_d.c`、`npc_factory_d.c`、`item_factory_d.c`、`ui_bridge_d.c`
  - `web/static/index.html`：已支援讀取 `/theme/theme.css` 與 `/theme/manifest.json`
- **多世界層**：`mudlib/worlds/`
  - `mudlib/worlds/forgotten-space/`（含 `manifest.json`，且已套用 Stage 0 安全修補於 `secure/fs_d.c`、`secure/ssh_d.c`、`std/guest.c`）
  - `mudlib/worlds/fsmud/`（含 `manifest.json`，注意其 `interstellar_d.c`、`ssh_d.c`、`dist_d.c` 目前位於 `daemon/` 而非 `secure/`）
  - `mudlib/worlds/_template/`（新世界範本）
- **工具與測試**：`mudlib/tools/`（`new_world.py`、`validate_world.py` 等）、`testlib/`（`make test` 核心回歸測試，目前 `277/277`）
- **待清理的舊頂層副本**：`forgotten-space/`、`fsmud/`（尚未全面退役，仍為 `Makefile` 舊 target 與部分腳本參考）

## 2.3 安全與部署現況
- **Stage 0 安全修補（已套用至 `mudlib/worlds/forgotten-space/`）**：
  - `secure/fs_d.c`：預設關閉遠端 LPC 原始碼寫檔與載入（`FS_ALLOW_CODE_MIRROR 0`），停止廣播任意 `read_file` 原始碼
  - `secure/ssh_d.c`：改為 default-deny 節點存取與身分字串消毒（`ssh_sanitize`）
  - `std/guest.c`：訪客指令白名單與長度限制，移除 `printf` DEBUG
- **Kubernetes（`~/src/Simba/k8s`）現況限制**：
  - Namespace `mud`（`clusters/k8s-cp1/tenants/wade.yaml`）：
    - `pod-security.kubernetes.io/enforce: restricted`（`runAsNonRoot: true`, `runAsUser: 10001`, `readOnlyRootFilesystem: true`）
    - `ResourceQuota`：`requests.cpu: 250m`, `requests.memory: 256Mi`, `limits.cpu: "1"`, `limits.memory: 512Mi`, **`persistentvolumeclaims: "1"`**, `requests.storage: 2Gi`
    - `1li.tw/hosts: mud.1li.tw`（由 `ValidatingAdmissionPolicy/tenant-network` 與 `.forgejo/automerge/check.py` 驗證）
  - 既有工作負載：`tenants/wade/mud.yaml`（佔用唯一的 `mud-data` PVC `/app/data`），並預備了 `tenants/wade/hub.yaml`（對應 `Dockerfile.hub` 與 `wadefs/mud-hub`）。

---

# 3. 目標架構（To-Be）：單一入口多世界平台

```text
                       HTTPS / WSS (https://mud.1li.tw)
                                     │
                 ┌───────────────────┴───────────────────┐
                 │         MudScript Gateway (Go)        │
                 │  - 統一 WebUI (mudlib/common/web/static)│
                 │  - World Registry (掃描 worlds/*/manifest.json)
                 │  - Session Router (/ws -> world_id)   │
                 │  - Federation Client (1 條連線 -> Hub) │
                 └────────┬────────────────────┬─────────┘
                          │                    │
              ┌───────────▼──────────┐ ┌──────▼───────────────┐
              │  Driver Instance A   │ │  Driver Instance B   │
              │  forgotten-space     │ │  fsmud               │
              │  Common: mudlib/common│ │  Common: mudlib/common│
              │  Data: /app/data/    │ │  Data: /app/data/    │
              │        forgotten-space│ │        fsmud        │
              └───────────┬──────────┘ └──────┬───────────────┘
                          └─────────┬─────────┘
                                    ▼
                        單一 PVC (/app/data)
                   ├── /app/data/forgotten-space/user/*.o
                   ├── /app/data/fsmud/user/*.o
                   └── /app/data/node_identity.json (節點金鑰/設定)
```

## 3.1 為什麼採用「單進程多 Driver 實例」（Gateway Pattern）
相比最初草案每個世界開一個 OS 進程 / Pod，現階段改採 **單一 Go Gateway 進程內管理多個 `driver.Driver` 實例**：
1. **完美貼合 `https://mud.1li.tw` 單一入口**：前端在同一個 origin 下取得 `/api/worlds` 清單，玩家選擇世界後透過同一套 `web/static` 連線到該世界。
2. **完全符合 k8s 配額**：`mud` namespace 只有 `1` 顆 PVC 與 `512Mi` 記憶體上限；單一 Pod 掛載 `/app/data` 即可同時讀寫 `data/forgotten-space/` 與 `data/fsmud/`，不需跨 Pod 共享儲存（RWX）。
3. **隔離與保護方式**：
   - `driver.Driver` 內移除全域 `cloneCounter`，改為實例內 `atomic.Uint64`（每個世界完全獨立的物件表、心跳、Macro 與 Goroutine context）。
   - Gateway 層在所有進入 `Driver` 的呼叫加上 `recover()` 防護，避免單一世界的 LPC 執行錯誤波及整個進程。
   - **保留未來演進空間**：Gateway 與世界實例之間以明確的介面（`WorldRuntime` interface）抽象，未來若規模擴大要拆分成「Gateway + Child Process IPC / Multi-Pod」，上層 WebUI 與協議無須重寫。

## 3.2 `DataPath` 與唯讀 `mudlib/` 分離（解決 `readOnlyRootFilesystem` 與多世界資料隔離）
目前 `driver/file.go` 的 `ResolveWritePath()` 將寫入直接解析到 `d.Config.MudLibPath`（迫使舊版用 symlink `data -> ../data`）。新架構需升級為三層路徑：

| 層級 | 設定欄位 | 權限 | 實際路徑範例 |
|---|---|---|---|
| **共用層** | `CommonPath` | 唯讀 | `mudlib/common` |
| **世界層** | `MudLibPath` | 唯讀 | `mudlib/worlds/forgotten-space` |
| **資料層** | `DataPath`（新增） | 可讀寫 | `/app/data/forgotten-space` |

路徑對應規則（在 `driver/file.go` 統一處理）：
- 任何讀寫 `/data/...` 與 `/log/...` 的操作，強制導向 `DataPath`（例如 `/data/user/wade.o` → `<DataPath>/user/wade.o`，實體為 `/app/data/forgotten-space/user/wade.o`）。
- 讀取一般程式碼與資源（`/std/`、`/d/`、`/area/`、`/include/`、`/cmds/`、`/manifest.json`）維持 `MudLibPath` → `CommonPath` → `EmbeddedFS` 的唯讀疊層順序。
- Web IDE 或線上存檔若在 k8s `readOnlyRootFilesystem: true` 下停用（或另寫入 `DataPath/overlay`），確保系統盤完全唯讀安全。

---

# 4. 統一 WebUI 與單一連線流程

延續「同一個 `web/static`」的決議，以 `mudlib/common/web/static/` 作為唯一前端程式碼來源，淘汰各世界分叉的 `index.html`。

## 4.1 玩家進入與選世界流程
1. 玩家開啟 `https://mud.1li.tw`，瀏覽器載入統一的 `mudlib/common/web/static/index.html`。
2. 頁面啟動時向 Gateway 請求 `GET /api/worlds`，取得所有可用世界列表（從 `mudlib/worlds/*/manifest.json` 動態讀取 `world_id`、`name`、`name_en`、`features`、`rating`、目前在線人數）。
3. **一條 WebSocket 連線打通大廳與世界**：
   - 連線至 `wss://mud.1li.tw/ws`。
   - 玩家在大廳點選 `forgotten-space` 或 `fsmud`（或透過 URL `?world=forgotten-space` 直接指定），前端發送控制封包：
     ```json
     { "type": "select_world", "world_id": "forgotten-space" }
     ```
   - Gateway 驗證 `world_id` 存在後，將該 WebSocket Session 綁定至對應的 `Driver` 實例，並呼叫 `AcceptConnection` + `logon`，進入該世界的登入與角色流程（帳號資料讀寫於 `/app/data/<world_id>/user/`）。
   - 同時前端載入 `/worlds/<world_id>/theme/manifest.json` 與 `theme.css` 套用該世界的視覺風格，並依 `manifest.json` 的 `i18n_overrides` 與 `features` 動態顯示面板。
4. **世界切換**：玩家執行 `quit` 登出或點擊 UI「切換世界」時，Gateway 正常觸發原世界的 `net_dead` / 離線清理並將 Session 退回 Lobby 狀態，不需斷開 WebSocket 即可重新選取另一個世界。

## 4.2 帳號定位（現階段與未來擴充）
- **Phase A（立即實作）**：大廳先選世界 → 進入後使用各世界獨立的 `data/<world_id>/user/*.o` 登入（延續既有 LPC `logon` / `user.c` 機制，開發成本最低且資料天然隔離）。
- **Phase B（後續可選）**：在 Gateway 層增加平台帳號系統（存於 `/app/data/platform/accounts/`），登入後簽發 Session Token，進入不同世界時自動帶入帳號綁定的世界角色，達成「單一帳號、各世界獨立角色」。

---

# 5. 去中心化 Federation 與 Hub 架構

## 5.1 Hub 的真實定位
- **人人平等、沒有唯一中央**：`hub.1li.tw`（`Dockerfile.hub` / `wadefs/mud-hub`）本身也是一台跑著完整 `mudlib/worlds/fsmud` 的伺服器，同時提供 WebSocket Relay 服務（`--hub none`）；其他玩家隨時可以用相同映像自己架一個 Hub。
- **節點與世界分離尋址**：當單一伺服器（如 `mud.1li.tw`）承載多個世界時，只對外建立 **一條** 到 Hub 的連線：
  - Server 層級具有唯一的 `node_id`（例如以 Ed25519 公鑰指紋或 UUID 產生，持久存於 `/app/data/node_identity.json`）。
  - 旗下每個世界以 `world_id@node_id` 識別（例如 `forgotten-space@mud.1li.tw`、`fsmud@mud.1li.tw`）。
  - 連線註冊時，Node 向 Hub 宣告自己託管的世界清單（`worlds: [{id, name, online_count}]`）。

## 5.2 k8s 部署注意事項（`mud` vs `mud-hub`）
在 `~/src/Simba/k8s/clusters/k8s-cp1/tenants/wade.yaml` 目前限制下：
- `mud.yaml`（多世界 Gateway，取代舊 `Dockerfile.forgotten-space`）使用唯一的 `mud-data` PVC（`1Gi`），掛載於 `/app/data`。
- `hub.yaml` 若一起部署在 `mud` namespace：
  - **選擇 1**：請 cluster admin 將 `wade.yaml` 的 `1li.tw/hosts` 加上 `hub.1li.tw` 並將 `persistentvolumeclaims` 調升至 `"2"`。
  - **選擇 2**：`hub.yaml` 暫時不使用 PVC（`fsmud` 世界資料改用 `emptyDir`），待日後有需求再持久化；`1li.tw/hosts` 仍需請 admin 加入 `hub.1li.tw`。

## 5.3 新版 Federation 協議（取代舊 `|` 字串封包）
全面以版本化 JSON Envelope 取代 `fs_d.c` / `ssh_d.c` 原本以 `|` 拼接的純文字封包：

```json
{
  "v": 1,
  "id": "uuid-v4",
  "ts": 1795850000,
  "from": { "node": "node-a", "world": "forgotten-space" },
  "to":   { "node": "*", "world": "*" },
  "type": "chat.broadcast",
  "payload": {
    "sender": "wade",
    "channel": "interstellar",
    "text": "大家好"
  },
  "sig": "base64-ed25519-signature"
}
```

### 安全邊界（承接 Stage 0 並協議化）
1. **節點認證**：`node.hello` 握手時以 `node_id` 對應的 Ed25519 私鑰簽章驗證身分，取代舊版文字欄位自報家門。
2. **重播防護**：檢查 `ts` 時間窗與 `id`（近期已處理 ID 快取）。
3. **嚴格白名單類型**：
   - `node.register` / `node.heartbeat` / `node.list`
   - `world.info`（提供世界名稱、描述、在線人數、公開標籤；**絕對不傳送 LPC 原始碼**）
   - `chat.broadcast` / `chat.tell`
   - `session.*`（僅限明確白名單內的唯讀查詢或聊天，不支援任意遠端 `command()`）
4. **淘汰舊模組清單**：
   - `fs_d.c` 的遠端 LPC 程式碼鏡像（`FS_ALLOW_CODE_MIRROR`）與 `read_file` 廣播 → **正式移除**
   - `dist_d.c` 遠端物件與背包同步 → **淘汰**
   - 統一各世界 `interstellar_d.c` 路徑或改由 Go Gateway 直接暴露標準 Efun / Bridge 給所有世界呼叫（解決 `forgotten-space/secure/interstellar_d.c` 與 `fsmud/daemon/interstellar_d.c` 路徑不一致問題）。

---

# 6. 可執行的改造路線圖

| Phase | 目標 | 具體涉及檔案與工作項目 | 驗收標準 |
|---|---|---|---|
| **Phase 0** | 基準安全與清理（已完成／收尾） | • Stage 0 patch 已套用至 `mudlib/worlds/forgotten-space`<br>• 清理舊 `data/`、確認 `mudlib/worlds/*` 與頂層 `forgotten-space/`、`fsmud/` 的最後差異並退役頂層舊目錄 | `make test` 全數通過；頂層只留 `mudlib/` 與 `testlib/` |
| **Phase 1** | `DataPath` 分離與 Driver 多實例化 | • `driver/driver.go`：`DriverConfig` 新增 `DataPath`、`LogPath`<br>• `driver/file.go`：`ResolveWritePath` / `ResolveReadPath` 將 `/data/*` 與 `/log/*` 導向 `DataPath`<br>• `driver/utils.go`：將全域 `cloneCounter` 移入 `Driver` struct | 同一 Go 進程同時啟動 `forgotten-space` 與 `fsmud` 兩個 `Driver`，讀寫完全不互相干擾且 `mudlib/` 可設為唯讀 |
| **Phase 2** | 單一入口 Multi-World Gateway | • 新增 `cmd/mud/main.go`（或重構 `cmd/fsmud/main.go`）：掃描 `mudlib/worlds/*/manifest.json` 建立 `WorldRegistry`<br>• 新增 `GET /api/worlds` 與 `WS /ws`（支援 `select_world` / `leave_world`）<br>• `internal/signaling/` 改為由 Gateway 統一路由到對應 `Driver` | 單一伺服器啟動同時載入兩個世界，透過 `http://localhost:8080` 可選世界進出並存檔至 `data/<world_id>/user/` |
| **Phase 3** | 統一 `web/static` 與大廳 UI | • 整合 `forgotten-space` 與 `fsmud` 前端特色進 `mudlib/common/web/static/`<br>• 加入世界選擇大廳頁面、主題 (`/worlds/<id>/theme/`) 動態切換與切換世界按鈕<br>• 移除各世界重複的 `web/static/index.html` | 一個 `web/static` 服務兩個世界，各自的風格、狀態欄與編輯器功能皆正常 |
| **Phase 4** | Federation v1 協議與安全認證 | • `internal/p2p/` 與 `internal/signaling/` 實作 JSON Envelope、Ed25519 `node_identity` 與多世界公告<br>• Gateway 層直接處理 `chat.*` / `world.info` 並透過統一介面通知各世界 `Driver`<br>• 淘汰 `fs_d.c` 鏡像殘留程式碼與 `dist_d.c` | 本地兩台 Gateway 透過本地 Hub 互通跨服聊天與世界資訊查詢，偽造簽章與重播封包被正確拒收 |
| **Phase 5** | 新版 Docker 與 k8s 上線 `1li.tw` | • 更新 `Dockerfile.forgotten-space`（或改名為 `Dockerfile` / `Dockerfile.mud`）改跑 Multi-World Gateway，掛載 `/app/data`<br>• 確認 `hub.yaml` 在 `wade.yaml` 取得 `hub.1li.tw` host（及 PVC/emptyDir 配置）<br>• 執行 `make hub` 與 `make k8s` 部署至 `1li.tw` | `https://mud.1li.tw` 可選 `forgotten-space` 與 `fsmud` 遊玩，且能透過 `wss://hub.1li.tw/ws` 與外部節點跨服通訊 |

---

# 7. 世界發佈與開發規範（附帶約定）

- **主開發目錄**：所有世界與共用修改一律在 `mudlib/common/` 與 `mudlib/worlds/<world_id>/` 進行；`testlib/` 僅作 Driver 核心自動化測試隔離環境。
- **新增世界流程**：使用 `python3 mudlib/tools/new_world.py` 從 `mudlib/worlds/_template` 衍生新世界，填妥 `manifest.json` 後放入 `mudlib/worlds/`，Gateway 重啟即自動納管。
- **驗證紀律**：每次修改 Go Driver 或共用 Mudlib 後皆執行 `make test`（`testlib` 隔離驗證）確保不破壞現有 Efun 與語法行為，再跑多世界啟動 smoke test。
