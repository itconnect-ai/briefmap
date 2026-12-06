package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/itconnect-ai/briefmap/internal/store"
)

func TestMCPStdioLifecycleToolsAndSafePatch(t *testing.T) {
	root := t.TempDir()
	dbPath := filepath.Join(t.TempDir(), "mcp.db")
	docPath := filepath.Join(root, "log.md")
	initial := "---\ntitle: Team Log\nstatus: active\n---\n# Log\n## Updates\n- 12-01 First item\n- 12-02 Second item\n"
	if err := os.WriteFile(docPath, []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}

	st, err := store.Open(root, store.OpenOptions{ExplicitDB: dbPath})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.Sync(false); err != nil {
		t.Fatal(err)
	}

	srv := &Server{Store: st, Version: "0.2.0", AutoSync: true}

	// 1. Initialize + tools/list over stdio buffer
	reqLines := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"briefmap_read","arguments":{"target":"log.md#updates","tail":true,"max_tokens":400,"format":"json"}}}`,
	}, "\n") + "\n"

	var out bytes.Buffer
	if err := srv.ServeStdio(context.Background(), strings.NewReader(reqLines), &out); err != nil {
		t.Fatalf("ServeStdio: %v", err)
	}
	respLines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(respLines) != 3 {
		t.Fatalf("expected 3 responses (notification ignored), got %d: %s", len(respLines), out.String())
	}

	// Extract section_hash from tool call #3
	var r3 struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
			IsError bool `json:"isError"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(respLines[2]), &r3); err != nil || r3.Result.IsError {
		t.Fatalf("unexpected read response: %s", respLines[2])
	}
	var readPayload store.ReadResult
	if err := json.Unmarshal([]byte(r3.Result.Content[0].Text), &readPayload); err != nil {
		t.Fatalf("unmarshal read payload: %v", err)
	}
	if readPayload.SectionHash == "" {
		t.Fatalf("expected non-empty section_hash")
	}

	// 2. Patch with WRONG hash must fail with conflict
	conflictResp := srv.HandleJSON([]byte(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"briefmap_patch","arguments":{"target":"log.md#updates","expected_hash":"deadbeef","mode":"append","content":"- 12-03 Bad"}}}`))
	b4, _ := json.Marshal(conflictResp)
	if !strings.Contains(string(b4), "conflict:") {
		t.Fatalf("expected hash conflict error, got: %s", string(b4))
	}

	// 3. Patch with CORRECT hash succeeds and appends cleanly
	okReq, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      5,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "briefmap_patch",
			"arguments": map[string]any{
				"target":        "log.md#updates",
				"expected_hash": readPayload.SectionHash,
				"mode":          "append",
				"content":       "- 12-06 Third item appended safely",
			},
		},
	})
	okResp := srv.HandleJSON(okReq)
	b5, _ := json.Marshal(okResp)
	if !strings.Contains(string(b5), "PATCHED (append)") {
		t.Fatalf("expected successful append patch, got: %s", string(b5))
	}
	diskBytes, _ := os.ReadFile(docPath)
	if !strings.Contains(string(diskBytes), "12-06 Third item appended safely") {
		t.Fatalf("patched content missing on disk: %s", string(diskBytes))
	}
}
