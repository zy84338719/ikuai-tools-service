package handler

import (
	"testing"
	"time"
)

func TestAIToolDefinitionsAndClassification(t *testing.T) {
	tools := aiToolDefinitions()
	if len(tools) < 10 {
		t.Fatalf("expected >=10 tool definitions, got %d", len(tools))
	}
	readCount, writeCount := 0, 0
	for _, td := range tools {
		fn, _ := td["function"].(map[string]any)
		name, _ := fn["name"].(string)
		if name == "" {
			t.Fatalf("missing tool name: %#v", td)
		}
		if isWriteAITool(name) {
			writeCount++
		} else {
			readCount++
		}
	}
	if readCount != 6 || writeCount != 6 {
		t.Fatalf("expected 6 read + 6 write tools, got %d read + %d write", readCount, writeCount)
	}
}

func TestPendingActionLifecycleAndGuards(t *testing.T) {
	act, err := proposeWriteTool("sess_1", "branch-hq", "block_client", `{"mac":"AA-BB-CC-DD-EE-FF","minutes":30,"reason":"abnormal traffic"}`)
	if err != nil {
		t.Fatalf("proposeWriteTool failed: %v", err)
	}
	if act.Status != "pending" || act.Params["mac"] != "aa:bb:cc:dd:ee:ff" {
		t.Fatalf("unexpected proposed action: %+v", act)
	}

	// Invalid MAC should fail validation.
	if _, err := proposeWriteTool("sess_1", "branch-hq", "block_client", `{"mac":"bad-mac"}`); err == nil {
		t.Fatal("expected error for invalid mac")
	}

	// Missing required port mapping params should fail.
	if _, err := proposeWriteTool("sess_1", "branch-hq", "create_port_mapping", `{"wan_port":"8080"}`); err == nil {
		t.Fatal("expected error for incomplete port mapping")
	}

	// Store lookup & list filter.
	got := getPendingAction(act.ID)
	if got == nil || got.ID != act.ID {
		t.Fatalf("expected action %s in store", act.ID)
	}
	list := listPendingActions("sess_1", "branch-hq")
	if len(list) == 0 {
		t.Fatal("expected at least 1 action for sess_1/branch-hq")
	}

	// Mark expired and confirm list reflects expiry.
	pendingActionsMu.Lock()
	pendingActions[act.ID].ExpiresAt = time.Now().Add(-1 * time.Minute)
	pendingActionsMu.Unlock()
	exp := getPendingAction(act.ID)
	if exp == nil || !time.Now().After(exp.ExpiresAt) {
		t.Fatalf("expected expired action, got %+v", exp)
	}
	// Clean up test entry.
	pendingActionsMu.Lock()
	delete(pendingActions, act.ID)
	pendingActionsMu.Unlock()
}

func TestObjectRefsPathMapping(t *testing.T) {
	cases := map[string]string{
		"ip":       "/objects/ip-objects/refs",
		"mac":      "/objects/mac-objects/refs",
		"port":     "/objects/port-objects/refs",
		"domain":   "/objects/domain-objects/refs",
		"ip6":      "/objects/ip6-objects/refs",
		"proto":    "/objects/proto-objects/refs",
		"time":     "/objects/time-objects/refs",
		"invalid":  "",
	}
	for k, want := range cases {
		if got := objectRefsV4Path(k); got != want {
			t.Errorf("objectRefsV4Path(%q) = %q, want %q", k, got, want)
		}
	}
}
