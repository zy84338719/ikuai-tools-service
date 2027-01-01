package wolbot

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/oekit/concurrency/async"
	"github.com/oekit/logx"
)

const (
	defaultBemfaServer = "bemfa.com"
	bemfaTLSPort       = 9503
	bemfaPlainPort     = 9501
	bemfaTCPPort       = 8344
	bemfaKeepAlive     = 60
	bemfaPingEvery     = 40 * time.Second
	bemfaTCPPingEvery  = 30 * time.Second
	bemfaReadTimeout   = 95 * time.Second
	bemfaDialTimeout   = 10 * time.Second
	bemfaOffDelay      = 3 * time.Second
)

// BemfaConfig configures the XiaoAi / MiHome voice channel via Bemfa cloud.
type BemfaConfig struct {
	Enabled     bool
	UID         string
	Topic       string
	TargetName  string
	Server      string
	Port        int
	TLS         bool
	Proto       string // auto | mqtt | tcp
	OffResetGap time.Duration
}

// BemfaStatus reports live connection state for the UI.
type BemfaStatus struct {
	Enabled    bool   `json:"enabled"`
	Connected  bool   `json:"connected"`
	Subscribed bool   `json:"subscribed"`
	Protocol   string `json:"protocol"`
	Topic      string `json:"topic"`
	LastMsg    string `json:"last_msg"`
	LastError  string `json:"last_error"`
	MsgCount   int64  `json:"msg_count"`
	WakeCount  int64  `json:"wake_count"`
}

// BemfaWorker maintains an outbound MQTT 3.1.1 / Bemfa TCP subscription to bemfa.com.
type BemfaWorker struct {
	cfg    BemfaConfig
	wakeFn func(actor string) (string, error)
	logger logx.Logger

	mu        sync.Mutex
	conn      net.Conn
	curProto  string
	connected bool
	sub       bool
	lastMsg   string
	lastError string

	preferTCP atomic.Bool
	msgCount  atomic.Int64
	wakeCount atomic.Int64
}

func NewBemfaWorker(cfg BemfaConfig, wakeFn func(actor string) (string, error), logger logx.Logger) *BemfaWorker {
	if logger == nil {
		logger = logx.NewStdLogger("wol-bemfa", logx.WithStdLevel(logx.LevelInfo))
	}
	if strings.TrimSpace(cfg.Server) == "" {
		cfg.Server = defaultBemfaServer
	}
	if cfg.OffResetGap <= 0 {
		cfg.OffResetGap = bemfaOffDelay
	}
	return &BemfaWorker{cfg: cfg, wakeFn: wakeFn, logger: logger}
}

func (w *BemfaWorker) Status() BemfaStatus {
	w.mu.Lock()
	defer w.mu.Unlock()
	return BemfaStatus{
		Enabled:    w.cfg.Enabled,
		Connected:  w.connected,
		Subscribed: w.sub,
		Protocol:   w.curProto,
		Topic:      w.cfg.Topic,
		LastMsg:    w.lastMsg,
		LastError:  w.lastError,
		MsgCount:   w.msgCount.Load(),
		WakeCount:  w.wakeCount.Load(),
	}
}

func (w *BemfaWorker) mqttAddr() string {
	port := w.cfg.Port
	if port <= 0 || port == bemfaTCPPort {
		if w.cfg.TLS {
			port = bemfaTLSPort
		} else {
			port = bemfaPlainPort
		}
	}
	return net.JoinHostPort(w.cfg.Server, fmt.Sprintf("%d", port))
}

func (w *BemfaWorker) tcpAddr() string {
	port := w.cfg.Port
	if port <= 0 || port == bemfaTLSPort || port == bemfaPlainPort {
		port = bemfaTCPPort
	}
	return net.JoinHostPort(w.cfg.Server, fmt.Sprintf("%d", port))
}

// Run connects and reconnects with exponential backoff until ctx is canceled.
func (w *BemfaWorker) Run(ctx context.Context) {
	backoff := time.Second
	for {
		if ctx.Err() != nil {
			return
		}
		err := w.session(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			w.setError(err.Error())
			w.logger.Warn("bemfa disconnected; reconnecting", "err", err)
		}
		w.setConnected(false, false)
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

func (w *BemfaWorker) session(ctx context.Context) error {
	switch strings.ToLower(strings.TrimSpace(w.cfg.Proto)) {
	case "tcp":
		return w.sessionTCP(ctx)
	case "mqtt":
		return w.sessionMQTT(ctx)
	default:
		if w.preferTCP.Load() {
			return w.sessionTCP(ctx)
		}
		if err := w.sessionMQTT(ctx); err != nil {
			if strings.Contains(err.Error(), "订阅被拒绝") {
				w.preferTCP.Store(true)
				w.logger.Info("bemfa MQTT subscribe rejected; falling back to TCP", "topic", w.cfg.Topic)
				return w.sessionTCP(ctx)
			}
			return err
		}
		return nil
	}
}

func closeOnCtx(conn net.Conn, ctx context.Context) func() {
	done := make(chan struct{})
	async.GoSafe(func() {
		select {
		case <-ctx.Done():
			_ = conn.Close()
		case <-done:
		}
	})
	return func() { close(done) }
}

func (w *BemfaWorker) sessionMQTT(ctx context.Context) error {
	addr := w.mqttAddr()
	d := net.Dialer{Timeout: bemfaDialTimeout}
	var conn net.Conn
	var err error
	if w.cfg.TLS {
		conn, err = tls.DialWithDialer(&d, "tcp", addr, &tls.Config{
			ServerName: w.cfg.Server,
			MinVersion: tls.VersionTLS12,
		})
	} else {
		conn, err = d.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("连接巴法云失败: %w", err)
	}
	defer func() { _ = conn.Close() }()
	defer closeOnCtx(conn, ctx)()

	w.attach(conn, "mqtt")
	defer w.detach()

	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	if _, err := conn.Write(mqttConnectPacket(strings.TrimSpace(w.cfg.UID), bemfaKeepAlive)); err != nil {
		return fmt.Errorf("发送 MQTT CONNECT 失败: %w", err)
	}
	pkt, body, err := mqttReadPacket(conn)
	if err != nil {
		return fmt.Errorf("读取 MQTT CONNACK 失败: %w", err)
	}
	if pkt>>4 != 2 || (len(body) >= 2 && body[1] != 0) {
		return fmt.Errorf("巴法云拒绝 MQTT 连接 (return=%d)", body)
	}

	topic := strings.TrimSpace(w.cfg.Topic)
	if _, err := conn.Write(mqttSubscribePacket(1, topic)); err != nil {
		return fmt.Errorf("发送 MQTT SUBSCRIBE 失败: %w", err)
	}
	pkt, body, err = mqttReadPacket(conn)
	if err != nil {
		return fmt.Errorf("读取 MQTT SUBACK 失败: %w", err)
	}
	if pkt>>4 != 9 || (len(body) >= 3 && body[2] == 0x80) {
		return fmt.Errorf("订阅被拒绝: topic=%q", topic)
	}
	_ = conn.SetDeadline(time.Time{})
	w.setConnected(true, true)
	w.logger.Info("bemfa MQTT subscribed", "addr", addr, "topic", topic)

	pingCtx, pingCancel := context.WithCancel(ctx)
	defer pingCancel()
	async.GoSafe(func() {
		t := time.NewTicker(bemfaPingEvery)
		defer t.Stop()
		for {
			select {
			case <-pingCtx.Done():
				return
			case <-t.C:
				_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
				if _, err := conn.Write([]byte{0xC0, 0x00}); err != nil {
					_ = conn.Close()
					return
				}
				_ = conn.SetWriteDeadline(time.Time{})
			}
		}
	})

	for {
		_ = conn.SetReadDeadline(time.Now().Add(bemfaReadTimeout))
		pkt, body, err := mqttReadPacket(conn)
		if err != nil {
			return err
		}
		if pkt>>4 == 3 {
			if t, payload, ok := mqttParsePublish(pkt, body); ok {
				w.handleMessage(t, payload)
			}
		}
	}
}

func (w *BemfaWorker) sessionTCP(ctx context.Context) error {
	addr := w.tcpAddr()
	d := net.Dialer{Timeout: bemfaDialTimeout}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("连接巴法云 TCP 失败: %w", err)
	}
	defer func() { _ = conn.Close() }()
	defer closeOnCtx(conn, ctx)()

	w.attach(conn, "tcp")
	defer w.detach()

	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	uid := strings.TrimSpace(w.cfg.UID)
	topic := strings.TrimSpace(w.cfg.Topic)
	if _, err := fmt.Fprintf(conn, "cmd=1&uid=%s&topic=%s\r\n", uid, topic); err != nil {
		return fmt.Errorf("发送 TCP 订阅失败: %w", err)
	}
	br := bufio.NewReader(conn)
	line, err := br.ReadString('\n')
	if err != nil {
		return fmt.Errorf("读取 TCP 订阅响应失败: %w", err)
	}
	if !strings.Contains(line, "res=1") {
		return fmt.Errorf("订阅被拒绝: topic=%q resp=%s", topic, strings.TrimSpace(line))
	}
	_ = conn.SetDeadline(time.Time{})
	w.preferTCP.Store(true)
	w.setConnected(true, true)
	w.logger.Info("bemfa TCP subscribed", "addr", addr, "topic", topic)

	pingCtx, pingCancel := context.WithCancel(ctx)
	defer pingCancel()
	async.GoSafe(func() {
		t := time.NewTicker(bemfaTCPPingEvery)
		defer t.Stop()
		for {
			select {
			case <-pingCtx.Done():
				return
			case <-t.C:
				_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
				if _, err := conn.Write([]byte("ping\r\n")); err != nil {
					_ = conn.Close()
					return
				}
				_ = conn.SetWriteDeadline(time.Time{})
			}
		}
	})

	for {
		_ = conn.SetReadDeadline(time.Now().Add(bemfaReadTimeout))
		line, err := br.ReadString('\n')
		if err != nil {
			return err
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if msg := kvValue(line, "msg"); msg != "" {
			w.handleMessage(kvValue(line, "topic"), msg)
		}
	}
}

func (w *BemfaWorker) handleMessage(topic, payload string) {
	msg := strings.TrimSpace(payload)
	w.msgCount.Add(1)
	w.mu.Lock()
	w.lastMsg = msg
	w.mu.Unlock()

	if !IsBemfaOn(msg) {
		return
	}
	if w.wakeFn == nil {
		return
	}
	if res, err := w.wakeFn("bemfa:" + topic); err != nil {
		w.setError(err.Error())
		w.logger.Warn("bemfa wake failed", "err", err)
		return
	} else {
		w.wakeCount.Add(1)
		w.logger.Info("bemfa wake succeeded", "result", res)
	}

	// Reset MiHome switch back to "off" after delay so next voice command stays "打开".
	resetTopic := strings.TrimSpace(w.cfg.Topic) + "/set"
	delay := w.cfg.OffResetGap
	async.GoSafe(func() {
		time.Sleep(delay)
		w.publish(resetTopic, "off")
	})
}

// TriggerTest simulates receiving "on" from XiaoAi / MiHome for UI testing.
func (w *BemfaWorker) TriggerTest() (string, error) {
	if w.wakeFn == nil {
		return "", fmt.Errorf("wake handler not configured")
	}
	return w.wakeFn("bemfa:test")
}

func (w *BemfaWorker) publish(topic, payload string) {
	w.mu.Lock()
	conn := w.conn
	proto := w.curProto
	w.mu.Unlock()
	if conn == nil {
		return
	}
	var pkt []byte
	if proto == "tcp" {
		pkt = []byte(fmt.Sprintf("cmd=2&uid=%s&topic=%s&msg=%s\r\n",
			strings.TrimSpace(w.cfg.UID), topic, payload))
	} else {
		pkt = mqttPublishPacket(topic, payload)
	}
	_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	_, _ = conn.Write(pkt)
	_ = conn.SetWriteDeadline(time.Time{})
}

func (w *BemfaWorker) attach(conn net.Conn, proto string) {
	w.mu.Lock()
	w.conn = conn
	w.curProto = proto
	w.mu.Unlock()
}

func (w *BemfaWorker) detach() {
	w.mu.Lock()
	w.conn = nil
	w.mu.Unlock()
}

func (w *BemfaWorker) setConnected(connected, subscribed bool) {
	w.mu.Lock()
	w.connected = connected
	w.sub = subscribed
	if connected && subscribed {
		w.lastError = ""
	}
	w.mu.Unlock()
}

func (w *BemfaWorker) setError(msg string) {
	w.mu.Lock()
	w.lastError = msg
	w.mu.Unlock()
}

func IsBemfaOn(msg string) bool {
	m := strings.ToLower(strings.TrimSpace(msg))
	if m == "on" || m == "open" || m == "1" || m == "true" || m == "开机" || m == "打开" {
		return true
	}
	return strings.HasPrefix(m, "on#")
}

func kvValue(line, key string) string {
	for _, part := range strings.Split(line, "&") {
		kv := strings.SplitN(part, "=", 2)
		if len(kv) == 2 && strings.TrimSpace(kv[0]) == key {
			return strings.TrimSpace(kv[1])
		}
	}
	return ""
}

// ── Minimal MQTT 3.1.1 Codec ──────────────────────────────────────────────────

func mqttRemainingLen(n int) []byte {
	var out []byte
	for {
		d := byte(n % 128)
		n /= 128
		if n > 0 {
			d |= 0x80
		}
		out = append(out, d)
		if n == 0 {
			return out
		}
	}
}

func mqttStr(s string) []byte {
	b := make([]byte, 2+len(s))
	binary.BigEndian.PutUint16(b, uint16(len(s)))
	copy(b[2:], s)
	return b
}

func mqttPacket(header byte, body []byte) []byte {
	out := make([]byte, 0, 1+4+len(body))
	out = append(out, header)
	out = append(out, mqttRemainingLen(len(body))...)
	return append(out, body...)
}

func mqttConnectPacket(clientID string, keepAlive int) []byte {
	var body []byte
	body = append(body, mqttStr("MQTT")...)
	body = append(body, 0x04) // MQTT 3.1.1
	body = append(body, 0x02) // Clean Session
	body = append(body, byte(keepAlive>>8), byte(keepAlive))
	body = append(body, mqttStr(clientID)...)
	return mqttPacket(0x10, body)
}

func mqttSubscribePacket(packetID uint16, topic string) []byte {
	var body []byte
	body = append(body, byte(packetID>>8), byte(packetID))
	body = append(body, mqttStr(topic)...)
	body = append(body, 0x00) // QoS 0
	return mqttPacket(0x82, body)
}

func mqttPublishPacket(topic, payload string) []byte {
	var body []byte
	body = append(body, mqttStr(topic)...)
	body = append(body, []byte(payload)...)
	return mqttPacket(0x30, body)
}

func mqttReadPacket(r io.Reader) (byte, []byte, error) {
	var hdr [1]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	multiplier := 1
	remLen := 0
	for i := 0; i < 4; i++ {
		var b [1]byte
		if _, err := io.ReadFull(r, b[:]); err != nil {
			return 0, nil, err
		}
		remLen += int(b[0]&0x7F) * multiplier
		if b[0]&0x80 == 0 {
			break
		}
		multiplier *= 128
	}
	if remLen > 1<<20 {
		return 0, nil, fmt.Errorf("mqtt packet too large: %d", remLen)
	}
	body := make([]byte, remLen)
	if remLen > 0 {
		if _, err := io.ReadFull(r, body); err != nil {
			return 0, nil, err
		}
	}
	return hdr[0], body, nil
}

func mqttParsePublish(hdr byte, body []byte) (topic string, payload string, ok bool) {
	if len(body) < 2 {
		return "", "", false
	}
	tlen := int(binary.BigEndian.Uint16(body[:2]))
	if 2+tlen > len(body) {
		return "", "", false
	}
	topic = string(body[2 : 2+tlen])
	pos := 2 + tlen
	qos := (hdr >> 1) & 0x03
	if qos > 0 {
		pos += 2
	}
	if pos > len(body) {
		return "", "", false
	}
	return topic, string(body[pos:]), true
}
