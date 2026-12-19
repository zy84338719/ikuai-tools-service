package wolbot

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"
)

func TestBuildMagicPacket(t *testing.T) {
	pkt, err := BuildMagicPacket("AA-BB-CC-DD-EE-01")
	if err != nil {
		t.Fatalf("build magic packet: %v", err)
	}
	if len(pkt) != 102 {
		t.Fatalf("expected 102 bytes, got %d", len(pkt))
	}
	for i := 0; i < 6; i++ {
		if pkt[i] != 0xFF {
			t.Fatalf("byte %d = %#x, want 0xFF", i, pkt[i])
		}
	}
	wantMAC := []byte{0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0x01}
	for rep := 0; rep < 16; rep++ {
		off := 6 + rep*6
		for j := 0; j < 6; j++ {
			if pkt[off+j] != wantMAC[j] {
				t.Fatalf("rep %d byte %d = %#x, want %#x", rep, j, pkt[off+j], wantMAC[j])
			}
		}
	}
	if _, err := BuildMagicPacket("bad-mac"); err == nil {
		t.Fatal("expected error for invalid MAC")
	}
}

func TestEngineColloquialAndAmbiguity(t *testing.T) {
	targets := []Target{
		{Name: "办公电脑A", MAC: "aa:bb:cc:dd:ee:01"},
		{Name: "办公电脑B", MAC: "aa:bb:cc:dd:ee:02"},
		{Name: "戴尔主机", MAC: "11:22:33:44:55:66"},
	}
	var woken []string
	eng := Engine{
		Targets: targets,
		WakeFn: func(tgt Target, _, _ string) (string, error) {
			woken = append(woken, tgt.Name)
			return "ok", nil
		},
	}

	// Colloquial wake with @mention and noise tokens.
	reply := eng.Handle("@开机助手 帮我打开一下戴尔")
	if !strings.Contains(reply, "已唤醒") || len(woken) != 1 || woken[0] != "戴尔主机" {
		t.Fatalf("unexpected wake result: reply=%q woken=%v", reply, woken)
	}

	// Ambiguous match must refuse to wake.
	amb := eng.Handle("开机 办公电脑")
	if !strings.Contains(amb, "匹配到多台") || len(woken) != 1 {
		t.Fatalf("expected ambiguity refusal, got %q woken=%v", amb, woken)
	}

	// Status and list commands.
	if st := eng.Handle("状态"); !strings.Contains(st, "在线") {
		t.Fatalf("unexpected status reply: %q", st)
	}
	if ls := eng.Handle("设备"); !strings.Contains(ls, "戴尔主机") {
		t.Fatalf("unexpected list reply: %q", ls)
	}
}

func TestBemfaTCPProtocolAndOffReset(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = ln.Close() }()

	_, portStr, _ := net.SplitHostPort(ln.Addr().String())
	var port int
	_, _ = fmt.Sscanf(portStr, "%d", &port)

	offCh := make(chan string, 2)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		br := bufio.NewReader(conn)
		subLine, err := br.ReadString('\n')
		if err != nil || !strings.Contains(subLine, "cmd=1") {
			return
		}
		_, _ = conn.Write([]byte("cmd=1&res=1&uid=uid123&topic=pc001\r\n"))
		// Push MiHome "on" voice command.
		_, _ = conn.Write([]byte("cmd=2&uid=uid123&topic=pc001&msg=on\r\n"))
		// Expect delayed "off" reset publish on pc001/set.
		for {
			line, err := br.ReadString('\n')
			if err != nil {
				return
			}
			if strings.Contains(line, "topic=pc001/set") && strings.Contains(line, "msg=off") {
				offCh <- strings.TrimSpace(line)
				return
			}
		}
	}()

	woken := make(chan string, 2)
	worker := NewBemfaWorker(BemfaConfig{
		Enabled:     true,
		UID:         "uid123",
		Topic:       "pc001",
		Server:      "127.0.0.1",
		Port:        port,
		TLS:         false,
		Proto:       "tcp",
		OffResetGap: 50 * time.Millisecond,
	}, func(actor string) (string, error) {
		woken <- actor
		return "ok", nil
	}, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go worker.Run(ctx)

	select {
	case actor := <-woken:
		if actor != "bemfa:pc001" {
			t.Fatalf("unexpected actor: %q", actor)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for bemfa wake trigger")
	}

	select {
	case offLine := <-offCh:
		if !strings.Contains(offLine, "msg=off") {
			t.Fatalf("unexpected off reset frame: %q", offLine)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for bemfa off reset frame")
	}

	st := worker.Status()
	if !st.Connected || !st.Subscribed || st.WakeCount != 1 {
		t.Fatalf("unexpected bemfa status: %+v", st)
	}
}
