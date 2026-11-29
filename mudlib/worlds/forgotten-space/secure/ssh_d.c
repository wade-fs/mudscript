#include "/include/config.h"
#include "/include/ansi.h"

// /secure/ssh_d.c
// SSH Daemon (Interstellar Network SSH-like Sessions)

inherit "/std/object";

mapping client_sessions;
mapping server_sessions;

void create() {
    ::create();
    client_sessions = ([]);
    server_sessions = ([]);
}

string generate_uuid() {
    return sprintf("%04x%04x-%04x-%04x-%04x-%04x%04x%04x",
        random(65536), random(65536),
        random(65536),
        random(65536),
        random(65536),
        random(65536), random(65536), random(65536));
}

// ──────────────────────────────────────────────────────────
// 共用網路傳輸層
// ──────────────────────────────────────────────────────────
void send_msg(string target_mudlib, string msg) {
    p2p_broadcast(msg, target_mudlib);
}

// ──────────────────────────────────────────────────────────
// CLIENT ROLE: 本機發起連線至遠端
// ──────────────────────────────────────────────────────────
void start_session(object player, string target_mudlib) {
    if (!player || !userp(player)) return;

    string session_id = generate_uuid();
    client_sessions[session_id] = player;

    player->set_temp("ssh_pending", session_id);
    player->set_temp("ssh_target", target_mudlib);
    
    tell_object(player, "$HIM$[Fantasy Space] $NOR$" + "正在請求連線至 " + target_mudlib + "...\n");

    string payload = player->query_id() + "|" + player->query_name();
    string msg = "fs_session|" + FS_MUDLIB_ID + "|" + target_mudlib + "|connect|" + session_id + "|" + payload;
    send_msg(target_mudlib, msg);
}

void client_send_input(object player, string cmd) {
    string session_id = player->query_temp("ssh_session_id");
    string target = player->query_temp("ssh_target");
    if (!session_id || !target) return;

    string msg = "fs_session|" + FS_MUDLIB_ID + "|" + target + "|input|" + session_id + "|" + cmd;
    send_msg(target, msg);
}

void client_send_disconnect(object player) {
    string session_id = player->query_temp("ssh_session_id");
    if (!session_id) session_id = player->query_temp("ssh_pending");
    string target = player->query_temp("ssh_target");
    if (!session_id || !target) return;

    string msg = "fs_session|" + FS_MUDLIB_ID + "|" + target + "|disconnect|" + session_id + "|Client closed";
    send_msg(target, msg);

    map_delete(client_sessions, session_id);
    player->delete_temp("ssh_session_id");
    player->delete_temp("ssh_pending");
    player->delete_temp("ssh_target");
    tell_object(player, "$HIM$[Fantasy Space] $NOR$" + "連線已關閉，你回到了現實。\n");
}

// ──────────────────────────────────────────────────────────
// SERVER ROLE: 遠端連入的 Guest 處理
// ──────────────────────────────────────────────────────────
void server_send_output(string target_mudlib, string session_id, string text) {
    string msg = "fs_session|" + FS_MUDLIB_ID + "|" + target_mudlib + "|output|" + session_id + "|" + text;
    send_msg(target_mudlib, msg);
}

void server_send_disconnect(string target_mudlib, string session_id, string reason) {
    string msg = "fs_session|" + FS_MUDLIB_ID + "|" + target_mudlib + "|disconnect|" + session_id + "|" + reason;
    send_msg(target_mudlib, msg);
    
    object guest = server_sessions[session_id];
    if (guest) {
        destruct(guest);
    }
    map_delete(server_sessions, session_id);
}

// ──────────────────────────────────────────────────────────
// 封包接收解析 (由 interstellar_d 呼叫)
// ──────────────────────────────────────────────────────────
void receive_fs_session(string content) {
    // fs_session | from | to | msg_type | session_id | payload...
    string *parts = explode(content, "|");
    if (sizeof(parts) < 5) return;

    string from_mudlib = parts[1];
    string to_mudlib   = parts[2];
    string msg_type    = parts[3];
    string session_id  = parts[4];
    
    // 只處理目標是本機 (或 *)
    if (to_mudlib != FS_MUDLIB_ID && to_mudlib != "*") return;
    // 忽略自己發給自己的廣播
    if (from_mudlib == FS_MUDLIB_ID) return;

    string payload = "";
    for (int i = 5; i < sizeof(parts); i++) {
        payload += parts[i];
        if (i < sizeof(parts) - 1) payload += "|";
    }

    // -- Client Role --
    if (msg_type == "ack") {
        object player = client_sessions[session_id];
        if (player && player->query_temp("ssh_pending") == session_id) {
            player->delete_temp("ssh_pending");
            player->set_temp("ssh_session_id", session_id);
            tell_object(player, "$HIM$[Fantasy Space] $NOR$" + "連線成功！你已登臨異界！\n\n");
            if (payload != "") tell_object(player, payload + "\n");
        }
        return;
    }
    if (msg_type == "deny") {
        object player = client_sessions[session_id];
        if (player) {
            player->delete_temp("ssh_pending");
            player->delete_temp("ssh_target");
            tell_object(player, "$RED$連線被拒絕：" + payload + "\n$NOR$");
            map_delete(client_sessions, session_id);
        }
        return;
    }
    if (msg_type == "output") {
        object player = client_sessions[session_id];
        if (player) {
            tell_object(player, payload); // 原始文字直出
        }
        return;
    }

    // -- Server / Client 雙向 --
    if (msg_type == "disconnect") {
        // 作為 Client 收到：
        object player = client_sessions[session_id];
        if (player) {
            tell_object(player, "$RED$\n【遠端伺服器中斷連線】" + payload + "\n$NOR$");
            player->delete_temp("ssh_session_id");
            player->delete_temp("ssh_pending");
            player->delete_temp("ssh_target");
            map_delete(client_sessions, session_id);
            return;
        }
        // 作為 Server 收到：
        object guest = server_sessions[session_id];
        if (guest) {
            tell_room(environment(guest), guest->query_name() + "化作一道光芒消失了。\n", ({ guest }));
            destruct(guest);
            map_delete(server_sessions, session_id);
        }
        return;
    }

    // -- Server Role --
    if (msg_type == "connect") {
        string *user_info = explode(payload, "|");
        string p_id = (sizeof(user_info) > 0) ? user_info[0] : "guest";
        string p_name = (sizeof(user_info) > 1) ? user_info[1] : "Guest";

        // [Stage0] 預設拒絕；只接受白名單節點，且黑名單優先。
        if (!ssh_accept_node(from_mudlib)) {
            send_msg(from_mudlib, "fs_session|" + FS_MUDLIB_ID + "|" + from_mudlib + "|deny|" + session_id + "|此節點未被允許訪問");
            return;
        }
        // [Stage0] 清理遠端提供的身分字串（避免 | 破壞封包、過長、控制字元）
        p_id   = ssh_sanitize(p_id, 16);
        p_name = ssh_sanitize(p_name, 24);
        if (p_id == "")   p_id = "guest";
        if (p_name == "") p_name = "Guest";
        
        object guest = clone_object("/std/guest.c");
        if (!guest) {
            send_msg("fs_session|" + FS_MUDLIB_ID + "|" + from_mudlib + "|deny|" + session_id + "|無法建立訪客實體");
            return;
        }

        guest->set_id(p_id);
        guest->set_name(p_name + "@" + from_mudlib); // wade@wade.mud
        guest->set_temp("ssh_session_id", session_id);
        guest->set_temp("ssh_remote_mud", from_mudlib);
        
        server_sessions[session_id] = guest;

        string welcome = "$HIG$歡迎來到 " + FS_MUDLIB_ID + "！這是一個全新的世界。\n$NOR$";
        send_msg(from_mudlib, "fs_session|" + FS_MUDLIB_ID + "|" + from_mudlib + "|ack|" + session_id + "|" + welcome);

        guest->move_to_start(); 
        tell_room(environment(guest), guest->query_name() + "化作一道光芒降臨此地。\n", ({ guest }));
        // 為了確保 command() 裡能觸發 catch_tell，需要透過一個延遲來讓環境就緒
        // 使用 call_out 來觸發 look，給物件一點時間初始化
        call_out("do_guest_look", 1, guest);
        return;
    }
    if (msg_type == "input") {
        object guest = server_sessions[session_id];
        if (guest) {
            // 使用 command() 以確保正確綁定 this_player() 狀態
            guest->do_remote_cmd(payload);
        }
        return;
    }
}

// ------------------------------------------------------------------
// [Stage0] 訪客連入政策：預設拒絕（default deny）
//   ssh_open = 1 可暫時開放所有節點（僅限測試，不建議正式使用）
//   ssh_allow／ssh_deny 以節點 ID 為鍵；黑名單優先於白名單
// ------------------------------------------------------------------
private int ssh_open = 0;
private mapping ssh_allow = ([ ]);
private mapping ssh_deny  = ([ ]);

int ssh_accept_node(string node_id) {
    if (!node_id || node_id == "") return 0;
    if (ssh_deny[node_id]) return 0;
    if (ssh_open) return 1;
    return ssh_allow[node_id] ? 1 : 0;
}

void ssh_allow_node(string node_id) { if (node_id && node_id != "") { ssh_allow[node_id] = 1; map_delete(ssh_deny, node_id); } }
void ssh_deny_node(string node_id)  { if (node_id && node_id != "") { ssh_deny[node_id] = 1;  map_delete(ssh_allow, node_id); } }
void ssh_remove_node(string node_id){ map_delete(ssh_allow, node_id); map_delete(ssh_deny, node_id); }

// 僅保留英數、底線、連字號與 @ . ，並限制長度
string ssh_sanitize(string s, int maxlen) {
    string out = "";
    string ch;
    string charset = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-.@";
    int i, n;
    if (!s) return "";
    n = strlen(s);
    for (i = 0; i < n && strlen(out) < maxlen; i++) {
        ch = substr(s, i, 1);
        if (strsrch(charset, ch) >= 0) out += ch;
    }
    return out;
}

void do_guest_look(object guest) {
    if (guest) guest->do_remote_cmd("look");
}
