package signaling

import (
	"encoding/json"
	"log"
	"strings"

	"mudos/driver"
	"mudos/internal/gateway"
)

type usernameUpdate struct {
	sid     string
	newName string
}

type disconnectEvent struct {
	sid     string
	worldID string
}

type Hub struct {
	clients         map[string]*Client
	register        chan *Client
	unregister      chan *Client
	forward         chan Message
	disconnects     chan disconnectEvent
	usernameUpdates chan usernameUpdate

	registry     gateway.WorldRegistry
	defaultWorld gateway.WorldRuntime
}

// NewHub 建立相容單一 Driver 模式的信令與 WebSocket Hub
func NewHub(d *driver.Driver) *Hub {
	rt := gateway.NewDriverRuntime(gateway.WorldManifest{WorldID: "default"}, d, "")
	reg := gateway.NewRegistry()
	_ = reg.Register(rt)

	h := &Hub{
		clients:         make(map[string]*Client),
		register:        make(chan *Client),
		unregister:      make(chan *Client),
		forward:         make(chan Message, 1024),
		disconnects:     make(chan disconnectEvent, 256),
		usernameUpdates: make(chan usernameUpdate, 256),
		registry:        reg,
		defaultWorld:    rt,
	}
	h.bindRuntimeCallbacks(rt)
	return h
}

// NewGatewayHub 建立 Multi-World Gateway 共用信令 Hub（支援 select_world / leave_world 路由）
func NewGatewayHub(reg *gateway.Registry) *Hub {
	h := &Hub{
		clients:         make(map[string]*Client),
		register:        make(chan *Client),
		unregister:      make(chan *Client),
		forward:         make(chan Message, 1024),
		disconnects:     make(chan disconnectEvent, 256),
		usernameUpdates: make(chan usernameUpdate, 256),
		registry:        reg,
	}
	for _, rt := range reg.Runtimes() {
		h.bindRuntimeCallbacks(rt)
	}
	return h
}

func (h *Hub) bindRuntimeCallbacks(rt gateway.WorldRuntime) {
	if rt == nil {
		return
	}
	worldID := rt.WorldID()
	rt.SetCallbacks(
		func(sid, newName string) {
			h.UpdateClientUsername(sid, newName)
		},
		func(sid string) {
			select {
			case h.disconnects <- disconnectEvent{sid: sid, worldID: worldID}:
			default:
			}
		},
		nil,
	)
}

func (h *Hub) sendToClient(client *Client, msg Message) {
	if client == nil {
		return
	}
	defer func() { recover() }()
	select {
	case client.Send <- msg:
	default:
	}
}

func (h *Hub) makeOutputCallback(client *Client, worldID string) func(string) {
	return func(mudText string) {
		if strings.HasPrefix(mudText, "__JSON_MSG__") {
			rawJSON := strings.TrimPrefix(mudText, "__JSON_MSG__")
			var customMsg Message
			if err := json.Unmarshal([]byte(rawJSON), &customMsg); err == nil {
				h.sendToClient(client, customMsg)
				return
			}
		}

		msgType := "mud_text"
		payload := mudText
		if strings.HasPrefix(mudText, "__RAW__") {
			msgType = "mud_html"
			payload = strings.TrimPrefix(mudText, "__RAW__")
		}
		h.sendToClient(client, Message{
			Type:    msgType,
			WorldID: worldID,
			Payload: payload,
		})
	}
}

func (h *Hub) attachWorld(client *Client, rt gateway.WorldRuntime) {
	if client == nil || rt == nil {
		return
	}
	if client.Runtime != nil {
		h.detachWorld(client, true)
	}

	worldID := rt.WorldID()
	pConn, err := rt.AttachSession(
		client.ID,
		client.Username,
		client.Language,
		h.makeOutputCallback(client, worldID),
		func() {
			h.sendToClient(client, Message{
				Type:    "world_selected",
				From:    "system",
				To:      client.ID,
				WorldID: worldID,
			})
		},
	)
	if err != nil {
		log.Printf("⚠️ 世界 %s 拒絕了 %s 的連線: %v", worldID, client.Username, err)
		client.Runtime = nil
		client.WorldID = ""
		client.MudConn = nil
		h.sendToClient(client, Message{
			Type:    "world_error",
			From:    "system",
			To:      client.ID,
			WorldID: worldID,
			Payload: err.Error(),
		})
		return
	}

	client.Runtime = rt
	client.WorldID = worldID
	client.MudConn = pConn
}

func (h *Hub) detachWorld(client *Client, notify bool) {
	if client == nil {
		return
	}
	oldWorldID := client.WorldID
	rt := client.Runtime
	pConn := client.MudConn

	client.Runtime = nil
	client.WorldID = ""
	client.MudConn = nil

	if rt != nil && pConn != nil {
		rt.DetachSession(pConn)
	}
	if notify && oldWorldID != "" {
		h.sendToClient(client, Message{
			Type:    "world_left",
			From:    "system",
			To:      client.ID,
			WorldID: oldWorldID,
		})
	}
}

func (h *Hub) sendLobbyState(client *Client) {
	if h.registry == nil {
		return
	}
	raw, err := json.Marshal(h.registry.List())
	if err != nil {
		return
	}
	h.sendToClient(client, Message{
		Type:    "lobby",
		From:    "system",
		To:      client.ID,
		Payload: string(raw),
	})
}

func (h *Hub) resolveWorld(worldID string) (gateway.WorldRuntime, bool) {
	if worldID == "" {
		if h.defaultWorld != nil {
			return h.defaultWorld, true
		}
		return nil, false
	}
	if h.registry != nil {
		if rt, ok := h.registry.Get(worldID); ok {
			return rt, true
		}
	}
	return nil, false
}

func (h *Hub) Run() {
	for {
		select {
		case upd := <-h.usernameUpdates:
			if client, ok := h.clients[upd.sid]; ok {
				client.Username = upd.newName
			}

		case disc := <-h.disconnects:
			if client, ok := h.clients[disc.sid]; ok && client.Runtime != nil && client.WorldID == disc.worldID {
				client.Runtime = nil
				client.WorldID = ""
				client.MudConn = nil
				if h.defaultWorld == nil {
					h.sendToClient(client, Message{
						Type:    "world_left",
						From:    "system",
						To:      client.ID,
						WorldID: disc.worldID,
					})
					h.sendLobbyState(client)
				}
			}

		case client := <-h.register:
			h.clients[client.ID] = client

			h.sendToClient(client, Message{
				Type:     "welcome",
				To:       client.ID,
				Username: client.Username,
			})

			if !client.IsP2P {
				if h.defaultWorld != nil {
					h.attachWorld(client, h.defaultWorld)
				} else if client.WorldID != "" {
					if rt, ok := h.resolveWorld(client.WorldID); ok {
						h.attachWorld(client, rt)
					} else {
						invalidID := client.WorldID
						client.WorldID = ""
						h.sendToClient(client, Message{
							Type:    "world_error",
							From:    "system",
							To:      client.ID,
							WorldID: invalidID,
							Payload: "unknown world: " + invalidID,
						})
						h.sendLobbyState(client)
					}
				} else {
					h.sendLobbyState(client)
				}
			}

			for id, peer := range h.clients {
				if id != client.ID {
					h.sendToClient(peer, Message{
						Type:     "peer-joined",
						From:     client.ID,
						To:       id,
						Username: client.Username,
					})
					h.sendToClient(client, Message{
						Type:     "peer-joined",
						From:     id,
						To:       client.ID,
						Username: peer.Username,
					})
				}
			}

			if client.IsP2P {
				h.BroadcastChat("SYSTEM", "一個新的 MUD 伺服器節點已加入星際網路。")
			}

		case client := <-h.unregister:
			if _, ok := h.clients[client.ID]; ok {
				delete(h.clients, client.ID)
				h.detachWorld(client, false)
				close(client.Send)
			}

			for id := range h.clients {
				if peer, ok := h.clients[id]; ok {
					h.sendToClient(peer, Message{
						Type:     "peer-left",
						From:     client.ID,
						To:       id,
						Username: client.Username,
					})
				}
			}

		case msg := <-h.forward:
			if sender, ok := h.clients[msg.From]; ok && !sender.IsP2P {
				msg.Username = sender.Username
			}

			switch msg.Type {
			case "select_world":
				client, ok := h.clients[msg.From]
				if !ok || client.IsP2P {
					continue
				}
				targetID := strings.TrimSpace(msg.WorldID)
				if targetID == "" {
					targetID = strings.TrimSpace(msg.Payload)
				}
				rt, found := h.resolveWorld(targetID)
				if !found {
					h.sendToClient(client, Message{
						Type:    "world_error",
						From:    "system",
						To:      client.ID,
						WorldID: targetID,
						Payload: "unknown world: " + targetID,
					})
					continue
				}
				h.attachWorld(client, rt)

			case "leave_world":
				client, ok := h.clients[msg.From]
				if !ok {
					continue
				}
				h.detachWorld(client, true)
				if h.defaultWorld == nil {
					h.sendLobbyState(client)
				}

			case "cmd":
				client, ok := h.clients[msg.From]
				if !ok || client.Runtime == nil || client.MudConn == nil {
					continue
				}
				client.Runtime.ProcessCommand(client.MudConn, msg.Payload)

			case "save_file":
				client, ok := h.clients[msg.From]
				if !ok || client.Runtime == nil || client.MudConn == nil {
					continue
				}
				var saveReq struct {
					Path    string `json:"path"`
					Content string `json:"content"`
				}
				if err := json.Unmarshal([]byte(msg.Payload), &saveReq); err != nil {
					if drv := client.Runtime.Driver(); drv != nil && client.MudConn.Object != nil {
						drv.TellObject(client.MudConn.Object, "❌ 存檔失敗：無效的 JSON 格式\n")
					}
					continue
				}
				okCompile, resolvedPath, errMsg := client.Runtime.SaveWebFile(client.MudConn, saveReq.Path, saveReq.Content)
				if okCompile {
					h.sendToClient(client, Message{
						Type:    "compile_success",
						From:    "system",
						To:      client.ID,
						WorldID: client.WorldID,
						Payload: resolvedPath,
					})
				} else {
					h.sendToClient(client, Message{
						Type:    "compile_error",
						From:    "system",
						To:      client.ID,
						WorldID: client.WorldID,
						Payload: errMsg,
					})
				}

			case "request_edit":
				client, ok := h.clients[msg.From]
				if !ok || client.Runtime == nil || client.MudConn == nil {
					continue
				}
				client.Runtime.ProcessCommand(client.MudConn, "edit "+msg.Payload)

			case "close_file":
				client, ok := h.clients[msg.From]
				if ok && client.Runtime != nil && client.MudConn != nil {
					client.Runtime.CloseEditor(client.MudConn)
				}

			case "chat":
				h.deliverChatToWorlds(msg.Username, msg.Payload)
				for id, peer := range h.clients {
					if peer.IsP2P || id != msg.From {
						h.sendToClient(peer, msg)
					}
				}

			default:
				if peer, ok := h.clients[msg.To]; ok {
					h.sendToClient(peer, msg)
				}
			}
		}
	}
}

func (h *Hub) deliverChatToWorlds(sender, content string) {
	if h.defaultWorld != nil {
		h.defaultWorld.ReceiveP2PMessage(sender, content)
		return
	}
	if reg, ok := h.registry.(*gateway.Registry); ok && reg != nil {
		for _, rt := range reg.Runtimes() {
			rt.ReceiveP2PMessage(sender, content)
		}
	}
}

func (h *Hub) UpdateClientUsername(id, newName string) {
	select {
	case h.usernameUpdates <- usernameUpdate{sid: id, newName: newName}:
	default:
	}
}

func (h *Hub) BroadcastChat(sender, content string) {
	h.forward <- Message{
		Type:     "chat",
		From:     "local",
		Username: sender,
		Payload:  content,
	}
}
