// Command ikuai-mcp is a lightweight stdio-to-Streamable-HTTP MCP bridge for
// desktop AI clients (e.g. Claude Desktop, Codex, Cursor) that launch local
// stdio subprocesses instead of connecting directly to /api/v1/mcp.
//
// All tool execution, human-confirmation gating, redaction, and audit logging
// remain centralized on the remote ikuai-tools-service /api/v1/mcp endpoint.
package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"
)

func envOrDefault(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func main() {
	defaultURL := envOrDefault("IKUAI_MCP_URL", "http://127.0.0.1:9997/api/v1/mcp")
	defaultKey := envOrDefault("IKUAI_API_KEY", "")
	defaultInsecure := strings.EqualFold(envOrDefault("IKUAI_INSECURE", ""), "true") || os.Getenv("IKUAI_INSECURE") == "1"

	endpoint := flag.String("url", defaultURL, "Remote iKuai MCP Streamable HTTP endpoint URL")
	apiKey := flag.String("api-key", defaultKey, "Optional API key sent as Authorization: Bearer <key>")
	insecure := flag.Bool("insecure", defaultInsecure, "Skip TLS certificate verification for self-signed LAN HTTPS")
	timeout := flag.Duration("timeout", 60*time.Second, "HTTP request timeout per MCP JSON-RPC call")
	flag.Parse()

	httpClient := &http.Client{
		Timeout: *timeout,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: *insecure}, //nolint:gosec // user-controlled LAN self-signed cert flag
		},
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var (
		sessionID   string
		protocolVer string
		outMu       sync.Mutex
	)
	writeLine := func(b []byte) {
		outMu.Lock()
		defer outMu.Unlock()
		_, _ = os.Stdout.Write(append(bytes.TrimSpace(b), '\n'))
	}

	send := func(raw []byte) error {
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 {
			return nil
		}
		var env struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
		}
		_ = json.Unmarshal(trimmed, &env)
		isNotification := env.ID == nil && strings.HasPrefix(env.Method, "notifications/")

		req, err := http.NewRequestWithContext(ctx, http.MethodPost, *endpoint, bytes.NewReader(trimmed))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		if strings.TrimSpace(*apiKey) != "" {
			req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(*apiKey))
		}
		if sessionID != "" {
			req.Header.Set("Mcp-Session-Id", sessionID)
		}
		if protocolVer != "" {
			req.Header.Set("MCP-Protocol-Version", protocolVer)
		}

		resp, err := httpClient.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()

		if sid := strings.TrimSpace(resp.Header.Get("Mcp-Session-Id")); sid != "" {
			sessionID = sid
		}

		body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		if err != nil {
			return err
		}
		if isNotification && (resp.StatusCode == http.StatusAccepted || resp.StatusCode == http.StatusNoContent) {
			return nil
		}
		if resp.StatusCode >= 400 {
			if isNotification {
				fmt.Fprintf(os.Stderr, "ikuai-mcp notification error (%d): %s\n", resp.StatusCode, strings.TrimSpace(string(body)))
				return nil
			}
			errResp, _ := json.Marshal(map[string]any{
				"jsonrpc": "2.0",
				"id":      env.ID,
				"error": map[string]any{
					"code":    -32000,
					"message": fmt.Sprintf("upstream HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body))),
				},
			})
			writeLine(errResp)
			return nil
		}

		ct := resp.Header.Get("Content-Type")
		if strings.Contains(ct, "text/event-stream") {
			for _, msg := range extractSSEMessages(body) {
				if env.Method == "initialize" {
					captureNegotiatedVersion(msg, &protocolVer)
				}
				writeLine(msg)
			}
			return nil
		}

		if len(bytes.TrimSpace(body)) > 0 {
			if env.Method == "initialize" {
				captureNegotiatedVersion(body, &protocolVer)
			}
			writeLine(body)
		}
		return nil
	}

	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 64*1024), 4<<20)
	for scanner.Scan() {
		if ctx.Err() != nil {
			break
		}
		line := scanner.Bytes()
		if err := send(line); err != nil {
			fmt.Fprintf(os.Stderr, "ikuai-mcp forward error: %v\n", err)
			var env struct {
				ID any `json:"id"`
			}
			_ = json.Unmarshal(line, &env)
			if env.ID != nil {
				errResp, _ := json.Marshal(map[string]any{
					"jsonrpc": "2.0",
					"id":      env.ID,
					"error":   map[string]any{"code": -32001, "message": err.Error()},
				})
				writeLine(errResp)
			}
		}
	}

	// Best-effort session cleanup when stdin closes.
	if sessionID != "" {
		delCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if req, err := http.NewRequestWithContext(delCtx, http.MethodDelete, *endpoint, nil); err == nil {
			req.Header.Set("Mcp-Session-Id", sessionID)
			if protocolVer != "" {
				req.Header.Set("MCP-Protocol-Version", protocolVer)
			}
			if strings.TrimSpace(*apiKey) != "" {
				req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(*apiKey))
			}
			if resp, err := httpClient.Do(req); err == nil {
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
			}
		}
	}
}

func captureNegotiatedVersion(raw []byte, out *string) {
	var res struct {
		Result struct {
			ProtocolVersion string `json:"protocolVersion"`
		} `json:"result"`
	}
	if json.Unmarshal(raw, &res) == nil && res.Result.ProtocolVersion != "" {
		*out = res.Result.ProtocolVersion
	}
}

func extractSSEMessages(body []byte) [][]byte {
	var msgs [][]byte
	var cur bytes.Buffer
	flush := func() {
		if cur.Len() > 0 {
			trimmed := bytes.TrimSpace(cur.Bytes())
			cp := make([]byte, len(trimmed))
			copy(cp, trimmed)
			msgs = append(msgs, cp)
			cur.Reset()
		}
	}
	for _, line := range strings.Split(string(body), "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" {
			flush()
			continue
		}
		if strings.HasPrefix(line, "data:") {
			if cur.Len() > 0 {
				cur.WriteByte('\n')
			}
			cur.WriteString(strings.TrimSpace(strings.TrimPrefix(line, "data:")))
		}
	}
	flush()
	return msgs
}
