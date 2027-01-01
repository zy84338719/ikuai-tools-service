package wolbot

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/oekit/concurrency/async"
	"github.com/oekit/logx"
)

const (
	DefaultWeComWSURL = "wss://openws.work.weixin.qq.com"
	wsHeartbeatEvery  = 30 * time.Second
	wsReadTimeout     = 90 * time.Second
	wsMaxReplyBytes   = 1900
)

// WeComBotCred represents one Enterprise WeChat Smart Robot credential.
type WeComBotCred struct {
	Label  string `json:"label"`
	BotID  string `json:"bot_id"`
	Secret string `json:"secret"`
}

// WeComBotView is a secret-masked representation exposed to the Web UI.
type WeComBotView struct {
	Label      string `json:"label"`
	BotID      string `json:"bot_id"`
	SecretMask string `json:"secret_mask"`
	Connected  bool   `json:"connected"`
	Subscribed bool   `json:"subscribed"`
	LastError  string `json:"last_error"`
	MsgCount   int64  `json:"msg_count"`
	LastMsgAt  string `json:"last_msg_at"`
}

// WeComBot maintains one outbound WebSocket connection to WeCom Smart Robot gateway.
type WeComBot struct {
	cred      WeComBotCred
	wsURL     string
	allowList []string
	handlerFn func(text, actor string) string
	logger    logx.Logger

	mu         sync.Mutex
	ws         *minimalWS
	connected  bool
	subscribed bool
	lastError  string
	lastMsgAt  string
	msgCount   atomic.Int64
}

func NewWeComBot(
	cred WeComBotCred,
	wsURL string,
	allowList []string,
	handlerFn func(text, actor string) string,
	logger logx.Logger,
) *WeComBot {
	if strings.TrimSpace(wsURL) == "" {
		wsURL = DefaultWeComWSURL
	}
	if strings.TrimSpace(cred.Label) == "" {
		cred.Label = "wecom-bot"
	}
	if logger == nil {
		logger = logx.NewStdLogger("wol-wecom", logx.WithStdLevel(logx.LevelInfo))
	}
	return &WeComBot{
		cred:      cred,
		wsURL:     wsURL,
		allowList: allowList,
		handlerFn: handlerFn,
		logger:    logger,
	}
}

func (b *WeComBot) Status() WeComBotView {
	b.mu.Lock()
	defer b.mu.Unlock()
	return WeComBotView{
		Label:      b.cred.Label,
		BotID:      b.cred.BotID,
		SecretMask: maskSecret(b.cred.Secret),
		Connected:  b.connected,
		Subscribed: b.subscribed,
		LastError:  b.lastError,
		MsgCount:   b.msgCount.Load(),
		LastMsgAt:  b.lastMsgAt,
	}
}

func (b *WeComBot) Run(ctx context.Context) {
	backoff := time.Second
	for {
		if ctx.Err() != nil {
			return
		}
		err := b.session(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			b.setError(err.Error())
			b.logger.Warn("wecom ws disconnected; reconnecting", "label", b.cred.Label, "err", err)
		}
		b.mu.Lock()
		wasSub := b.subscribed
		b.connected = false
		b.subscribed = false
		b.mu.Unlock()
		if wasSub {
			backoff = time.Second
		}
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		if backoff < 60*time.Second {
			backoff *= 2
		}
	}
}

func (b *WeComBot) session(ctx context.Context) error {
	conn, err := dialMinimalWS(ctx, b.wsURL, 15*time.Second)
	if err != nil {
		return err
	}
	b.mu.Lock()
	b.ws = conn
	b.connected = true
	b.subscribed = false
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		b.ws = nil
		b.connected = false
		b.subscribed = false
		b.mu.Unlock()
		_ = conn.Close()
	}()

	// Close socket immediately when context is canceled.
	stopWatch := make(chan struct{})
	defer close(stopWatch)
	stopWatcher := func() {
		select {
		case <-ctx.Done():
			_ = conn.Close()
		case <-stopWatch:
		}
	}
	async.GoSafe(stopWatcher)

	// Subscribe frame.
	if err := conn.WriteText(mustJSON(map[string]any{
		"cmd":     "aibot_subscribe",
		"headers": map[string]any{"req_id": randomReqID()},
		"body":    map[string]any{"bot_id": b.cred.BotID, "secret": b.cred.Secret},
	})); err != nil {
		return err
	}

	// Heartbeat loop.
	hbCtx, hbCancel := context.WithCancel(ctx)
	defer hbCancel()
	async.GoSafe(func() {
		t := time.NewTicker(wsHeartbeatEvery)
		defer t.Stop()
		for {
			select {
			case <-hbCtx.Done():
				return
			case <-t.C:
				_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
				if err := conn.WriteText(`{"cmd":"ping"}`); err != nil {
					_ = conn.Close()
					return
				}
				_ = conn.SetWriteDeadline(time.Time{})
			}
		}
	})

	for {
		_ = conn.SetReadDeadline(time.Now().Add(wsReadTimeout))
		op, payload, err := conn.ReadMessage()
		if err != nil {
			return err
		}
		if op == 0x2 { // binary ignored
			continue
		}
		b.handleFrame(payload)
	}
}

func (b *WeComBot) handleFrame(data []byte) {
	var msg map[string]any
	if err := json.Unmarshal(data, &msg); err != nil {
		return
	}
	cmd, _ := msg["cmd"].(string)
	switch cmd {
	case "pong":
		return
	case "aibot_msg_callback":
		async.GoSafe(func() { b.onMessage(msg) })
	case "":
		if code, ok := msg["errcode"].(float64); ok {
			b.mu.Lock()
			if int(code) == 0 {
				b.subscribed = true
				b.lastError = ""
			} else {
				b.lastError = fmt.Sprintf("订阅失败 errcode=%v errmsg=%v", int(code), msg["errmsg"])
			}
			b.mu.Unlock()
		}
	}
}

func (b *WeComBot) onMessage(msg map[string]any) {
	headers, _ := msg["headers"].(map[string]any)
	body, _ := msg["body"].(map[string]any)
	reqID, _ := headers["req_id"].(string)
	from, _ := body["from"].(map[string]any)
	user, _ := from["userid"].(string)
	mtype, _ := body["msgtype"].(string)

	b.msgCount.Add(1)
	b.mu.Lock()
	b.lastMsgAt = time.Now().Format("2006-01-02 15:04:05")
	conn := b.ws
	b.mu.Unlock()

	if len(b.allowList) > 0 && !containsStr(b.allowList, user) {
		_ = b.reply(conn, reqID, "没有权限。")
		return
	}
	if mtype != "text" {
		_ = b.reply(conn, reqID, "目前只认文字指令哦，试试发 `打开 设备名`。")
		return
	}
	textObj, _ := body["text"].(map[string]any)
	text, _ := textObj["content"].(string)

	answer := "服务暂不可用"
	if b.handlerFn != nil {
		answer = b.handlerFn(text, user)
	}
	_ = b.reply(conn, reqID, answer)
}

func (b *WeComBot) reply(conn *minimalWS, reqID, content string) error {
	if conn == nil || strings.TrimSpace(reqID) == "" {
		return fmt.Errorf("missing active connection or req_id")
	}
	return conn.WriteText(mustJSON(map[string]any{
		"cmd":     "aibot_respond_msg",
		"headers": map[string]any{"req_id": reqID},
		"body": map[string]any{
			"msgtype": "stream",
			"stream": map[string]any{
				"id":      randomReqID(),
				"finish":  true,
				"content": truncateUTF8(content, wsMaxReplyBytes),
			},
		},
	}))
}

func (b *WeComBot) setError(msg string) {
	b.mu.Lock()
	b.lastError = msg
	b.mu.Unlock()
}

// ── Minimal RFC 6455 WebSocket Client ─────────────────────────────────────────

type minimalWS struct {
	conn net.Conn
	br   *bufio.Reader
	wmu  sync.Mutex
}

func dialMinimalWS(ctx context.Context, rawURL string, timeout time.Duration) (*minimalWS, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	host := u.Host
	if !strings.Contains(host, ":") {
		if u.Scheme == "wss" {
			host += ":443"
		} else {
			host += ":80"
		}
	}
	d := net.Dialer{Timeout: timeout}
	var conn net.Conn
	if u.Scheme == "wss" {
		conn, err = tls.DialWithDialer(&d, "tcp", host, &tls.Config{
			ServerName: u.Hostname(),
			MinVersion: tls.VersionTLS12,
		})
	} else {
		conn, err = d.DialContext(ctx, "tcp", host)
	}
	if err != nil {
		return nil, err
	}

	keyBytes := make([]byte, 16)
	_, _ = rand.Read(keyBytes)
	secKey := base64.StdEncoding.EncodeToString(keyBytes)
	path := u.RequestURI()
	if path == "" {
		path = "/"
	}
	req := fmt.Sprintf(
		"GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n\r\n",
		path, u.Host, secKey,
	)
	_ = conn.SetDeadline(time.Now().Add(timeout))
	if _, err := conn.Write([]byte(req)); err != nil {
		_ = conn.Close()
		return nil, err
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodGet})
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusSwitchingProtocols {
		_ = conn.Close()
		return nil, fmt.Errorf("websocket upgrade failed: HTTP %d", resp.StatusCode)
	}
	expected := computeWSAccept(secKey)
	if resp.Header.Get("Sec-WebSocket-Accept") != expected {
		_ = conn.Close()
		return nil, fmt.Errorf("invalid Sec-WebSocket-Accept")
	}
	_ = conn.SetDeadline(time.Time{})
	return &minimalWS{conn: conn, br: br}, nil
}

func computeWSAccept(secKey string) string {
	h := sha1.New()
	_, _ = h.Write([]byte(secKey + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	return base64.StdEncoding.EncodeToString(h.Sum(nil))
}

func (w *minimalWS) Close() error                       { return w.conn.Close() }
func (w *minimalWS) SetReadDeadline(t time.Time) error  { return w.conn.SetReadDeadline(t) }
func (w *minimalWS) SetWriteDeadline(t time.Time) error { return w.conn.SetWriteDeadline(t) }

func (w *minimalWS) WriteText(s string) error {
	return w.writeFrame(0x1, []byte(s))
}

func (w *minimalWS) writeFrame(opcode byte, payload []byte) error {
	w.wmu.Lock()
	defer w.wmu.Unlock()
	var hdr [14]byte
	hdr[0] = 0x80 | (opcode & 0x0F)
	n := len(payload)
	hLen := 2
	hdr[1] = 0x80 // masked client frame
	switch {
	case n < 126:
		hdr[1] |= byte(n)
	case n <= 65535:
		hdr[1] |= 126
		binary.BigEndian.PutUint16(hdr[2:4], uint16(n))
		hLen = 4
	default:
		hdr[1] |= 127
		binary.BigEndian.PutUint64(hdr[2:10], uint64(n))
		hLen = 10
	}
	var mask [4]byte
	_, _ = rand.Read(mask[:])
	copy(hdr[hLen:hLen+4], mask[:])
	hLen += 4

	masked := make([]byte, n)
	for i := 0; i < n; i++ {
		masked[i] = payload[i] ^ mask[i%4]
	}
	buf := make([]byte, 0, hLen+n)
	buf = append(buf, hdr[:hLen]...)
	buf = append(buf, masked...)
	_, err := w.conn.Write(buf)
	return err
}

func (w *minimalWS) ReadMessage() (byte, []byte, error) {
	for {
		var h [2]byte
		if _, err := io.ReadFull(w.br, h[:]); err != nil {
			return 0, nil, err
		}
		op := h[0] & 0x0F
		masked := (h[1] & 0x80) != 0
		plen := uint64(h[1] & 0x7F)
		switch plen {
		case 126:
			var ext [2]byte
			if _, err := io.ReadFull(w.br, ext[:]); err != nil {
				return 0, nil, err
			}
			plen = uint64(binary.BigEndian.Uint16(ext[:]))
		case 127:
			var ext [8]byte
			if _, err := io.ReadFull(w.br, ext[:]); err != nil {
				return 0, nil, err
			}
			plen = binary.BigEndian.Uint64(ext[:])
		}
		if plen > 4<<20 {
			return 0, nil, fmt.Errorf("ws frame too large: %d", plen)
		}
		var mask [4]byte
		if masked {
			if _, err := io.ReadFull(w.br, mask[:]); err != nil {
				return 0, nil, err
			}
		}
		data := make([]byte, plen)
		if plen > 0 {
			if _, err := io.ReadFull(w.br, data); err != nil {
				return 0, nil, err
			}
		}
		if masked {
			for i := range data {
				data[i] ^= mask[i%4]
			}
		}
		switch op {
		case 0x8: // close
			return op, data, io.EOF
		case 0x9: // ping -> pong
			_ = w.writeFrame(0xA, data)
			continue
		case 0xA: // pong
			continue
		default:
			return op, data, nil
		}
	}
}

func randomReqID() string {
	buf := make([]byte, 8)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func containsStr(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func maskSecret(s string) string {
	if len(s) <= 8 {
		return "****"
	}
	return s[:3] + "****" + s[len(s)-4:]
}

func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := s[:maxBytes]
	for len(cut) > 0 {
		r := []rune(cut)
		if string(r) == cut {
			break
		}
		cut = cut[:len(cut)-1]
	}
	return cut
}
