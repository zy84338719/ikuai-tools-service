package agenthub_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net"
	"testing"
	"time"

	kclient "github.com/cloudwego/kitex/client"
	kserver "github.com/cloudwego/kitex/server"
	"github.com/zy84338719/ikuai-agent/agentrpc"
	agent "github.com/zy84338719/ikuai-agent/agentrpc/kitex_gen/agent"
	"github.com/zy84338719/ikuai-agent/agentrpc/kitex_gen/agent/agentgatewayservice"
	"github.com/zy84338719/ikuai-tools-service/internal/agenthub"
	"github.com/zy84338719/ikuai-tools-service/internal/conf"
	"github.com/zy84338719/ikuai-tools-service/internal/ikuai"
	"github.com/zy84338719/ikuai-tools-service/internal/pkg/crypto"
	"github.com/zy84338719/ikuai-tools-service/internal/repo/db"
	"github.com/zy84338719/ikuai-tools-service/internal/repo/db/model"
)

func TestAgentHubEndToEndKitexBidiStream(t *testing.T) {
	tmp := t.TempDir()
	if err := crypto.Init("", tmp+"/.master.key"); err != nil {
		t.Fatalf("crypto init: %v", err)
	}
	if err := db.Init(&conf.DatabaseConfig{
		Driver: "sqlite",
		DBName: tmp + "/hub.db",
	}); err != nil {
		t.Fatalf("db init: %v", err)
	}
	defer func() { _ = db.Close() }()

	// Start real CloudWeGo Kitex AgentGatewayService server on an ephemeral port.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	hub := agenthub.New(15, 5, 10)
	tcpAddr, err := net.ResolveTCPAddr("tcp", addr)
	if err != nil {
		t.Fatalf("resolve addr: %v", err)
	}
	svr := agentgatewayservice.NewServer(hub, kserver.WithServiceAddr(tcpAddr))
	go func() { _ = svr.Run() }()
	defer func() { _ = svr.Stop() }()
	time.Sleep(250 * time.Millisecond)

	ctx := context.Background()

	// 1. Mint a one-time enrollment token (with router alias).
	enrollTok, _, err := hub.CreateEnrollmentToken(ctx, "branch-e2e", "上海分部路由", "full_control", time.Hour)
	if err != nil {
		t.Fatalf("create enrollment token: %v", err)
	}

	// 2. Dial real Kitex HTTP/2 gRPC bidi stream and enroll.
	cli, err := agentgatewayservice.NewClient(
		"ikuai-agent-gateway",
		kclient.WithHostPorts(addr),
		kclient.WithRPCTimeout(0),
	)
	if err != nil {
		t.Fatalf("new kitex client: %v", err)
	}

	streamCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	stream, err := cli.Connect(streamCtx)
	if err != nil {
		t.Fatalf("connect stream: %v", err)
	}
	_ = stream.Send(&agent.AgentEnvelope{
		Payload: &agent.AgentEnvelope_Register{
			Register: &agent.AgentRegister{
				EnrollmentToken: enrollTok,
				Hostname:        "edge-host-01",
				Version:         "0.1.0",
				RouterName:      "branch-e2e",
				PermissionMode:  agent.PermissionMode_PERMISSION_MODE_FULL_CONTROL,
			},
		},
	})

	ackEnv, err := stream.Recv()
	if err != nil {
		t.Fatalf("recv register ack: %v", err)
	}
	ack := ackEnv.GetAck()
	if ack == nil || !ack.Ok || ack.AgentId == "" || ack.SecretKey == "" {
		t.Fatalf("unexpected register ack: %+v", ack)
	}

	// 3. Stream gzip-compressed telemetry batch over the bidi stream.
	bigSys := `{"hostname":"branch-ikuai","verinfo":"4.0.318","padding":"` + hex.EncodeToString(make([]byte, 200)) + `"}`
	batch, err := agentrpc.EncodeTelemetryBatch(1, []*agent.TelemetrySnapshot{
		{
			CollectedAtUnix: time.Now().Unix(),
			RouterVersion:   "4.0.318",
			SystemJson:      bigSys,
			InterfacesJson:  `[{"interface":"wan1","addr":"10.99.0.1"}]`,
		},
	}, false, 128)
	if err != nil {
		t.Fatalf("encode telemetry: %v", err)
	}
	if !batch.GzipCompressed {
		t.Fatal("expected gzip batch")
	}
	if err := stream.Send(&agent.AgentEnvelope{
		Payload: &agent.AgentEnvelope_Telemetry{Telemetry: batch},
	}); err != nil {
		t.Fatalf("send telemetry: %v", err)
	}

	// Wait for telemetry persistence.
	var sample model.TelemetrySample
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if err := db.GetDB().Where("router_name = ?", "branch-e2e").First(&sample).Error; err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if sample.ID == 0 {
		t.Fatal("telemetry sample not persisted")
	}

	// 4. Start agent-side RPC responder loop on the bidi stream.
	go func() {
		for {
			env, err := stream.Recv()
			if err != nil {
				return
			}
			switch p := env.GetPayload().(type) {
			case *agent.ServerEnvelope_RpcReq:
				req := p.RpcReq
				if !agentrpc.VerifyRPCRequest(ack.SecretKey, req, time.Now().Unix(), 300) {
					_ = stream.Send(&agent.AgentEnvelope{
						Payload: &agent.AgentEnvelope_RpcResp{
							RpcResp: &agent.RPCResponse{ReqId: req.ReqId, Ok: false, HttpStatus: 401, Msg: "bad sig"},
						},
					})
					continue
				}
				_ = stream.Send(&agent.AgentEnvelope{
					Payload: &agent.AgentEnvelope_RpcResp{
						RpcResp: &agent.RPCResponse{
							ReqId:      req.ReqId,
							Ok:         true,
							HttpStatus: 200,
							Msg:        "ok",
							BodyJson:   `{"echo_path":"` + req.Path + `"}`,
						},
					},
				})
			}
		}
	}()

	// 5. Invoke unified ikuai.Manager.RawCall -> signed RPC over Kitex bidi stream -> reply.
	mgr, err := ikuai.EnsureRouterByName("branch-e2e")
	if err != nil {
		t.Fatalf("ensure router manager: %v", err)
	}
	raw, err := mgr.RawCall(ctx, "GET", "/routing/static", nil, nil, false)
	if err != nil {
		t.Fatalf("agent rpc failed: %v", err)
	}
	var got map[string]string
	if err := json.Unmarshal(raw, &got); err != nil || got["echo_path"] != "/routing/static" {
		t.Fatalf("unexpected rpc reply: %s", string(raw))
	}

	// 6. Verify reusing the one-time enrollment token is rejected.
	dupStream, err := cli.Connect(streamCtx)
	if err != nil {
		t.Fatalf("connect dup stream: %v", err)
	}
	_ = dupStream.Send(&agent.AgentEnvelope{
		Payload: &agent.AgentEnvelope_Register{
			Register: &agent.AgentRegister{
				EnrollmentToken: enrollTok,
				Hostname:        "rogue-host",
				RouterName:      "branch-e2e",
			},
		},
	})
	dupAckEnv, _ := dupStream.Recv()
	if dupAckEnv != nil && dupAckEnv.GetAck() != nil && dupAckEnv.GetAck().Ok {
		t.Fatal("expected already-used enrollment token to be rejected")
	}
	_ = dupStream.Close()

	// 7. Verify signed reconnect works on a fresh stream.
	reStream, err := cli.Connect(streamCtx)
	if err != nil {
		t.Fatalf("connect reconnect stream: %v", err)
	}
	now := time.Now().Unix()
	nonce := make([]byte, 8)
	_, _ = rand.Read(nonce)
	nonceStr := hex.EncodeToString(nonce)
	seq := uint64(5)
	_ = reStream.Send(&agent.AgentEnvelope{
		Payload: &agent.AgentEnvelope_Register{
			Register: &agent.AgentRegister{
				AgentId:       ack.AgentId,
				Signature:     agentrpc.SignRegister(ack.SecretKey, ack.AgentId, seq, now, nonceStr),
				Seq:           seq,
				TimestampUnix: now,
				Nonce:         nonceStr,
				Hostname:      "edge-host-01",
				PermissionMode: agent.PermissionMode_PERMISSION_MODE_FULL_CONTROL,
			},
		},
	})
	reAckEnv, err := reStream.Recv()
	if err != nil || reAckEnv.GetAck() == nil || !reAckEnv.GetAck().Ok {
		t.Fatalf("expected signed reconnect ok, got err=%v ack=%+v", err, reAckEnv.GetAck())
	}
	_ = reStream.Close()

	// 8. Tighten server-side permission to read_proxy and verify UpdateAgent persists effective permission.
	ro := "read_proxy"
	updated, err := hub.UpdateAgent(ctx, ack.AgentId, &ro, nil, nil)
	if err != nil || updated.EffectivePermission != "read_proxy" {
		t.Fatalf("expected read_proxy effective permission, got %+v err=%v", updated, err)
	}
}
