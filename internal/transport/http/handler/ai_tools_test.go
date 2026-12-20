package handler

import (
	"context"
	"testing"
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

func TestPendingActionValidationAndObjectRefs(t *testing.T) {
	ctx := context.Background()
	if _, err := proposeWriteTool(ctx, "sess_1", "branch-hq", "block_client", `{"mac":"bad-mac"}`); err == nil {
		t.Fatal("expected error for invalid mac")
	}
	if _, err := proposeWriteTool(ctx, "sess_1", "branch-hq", "create_port_mapping", `{"wan_port":"8080"}`); err == nil {
		t.Fatal("expected error for incomplete port mapping")
	}
}

func TestObjectRefsPathMapping(t *testing.T) {
	cases := map[string]string{
		"ip":       "/ip-objects/ref",
		"mac":      "/mac-objects/ref",
		"port":     "/port-objects/ref",
		"domain":   "/domain-objects/ref",
		"ip6":      "/ip6-objects/ref",
		"proto":    "/proto-objects/ref",
		"time":     "/time-objects/ref",
		"invalid":  "",
	}
	for k, want := range cases {
		if got := objectRefsV4Path(k); got != want {
			t.Errorf("objectRefsV4Path(%q) = %q, want %q", k, got, want)
		}
	}
}
