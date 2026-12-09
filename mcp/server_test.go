package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	pekodex "github.com/pekodex/go"
)

type stubClient struct {
	handler func(req pekodex.HTTPRequest) (*pekodex.HTTPResponse, error)
}

func (s *stubClient) Send(_ context.Context, req pekodex.HTTPRequest) (*pekodex.HTTPResponse, error) {
	return s.handler(req)
}

func TestMCPHandshakeAndToolsList(t *testing.T) {
	srv := NewServer("", nil)

	initResp := srv.HandleMessage(context.Background(), map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params":  map[string]any{},
	})
	res, ok := initResp["result"].(map[string]any)
	if !ok || res["protocolVersion"] != ProtocolVersion {
		t.Fatalf("unexpected initialize response: %+v", initResp)
	}

	// Notification must return nil
	notifResp := srv.HandleMessage(context.Background(), map[string]any{
		"jsonrpc": "2.0",
		"method":  "notifications/initialized",
	})
	if notifResp != nil {
		t.Fatalf("expected nil for notification, got %+v", notifResp)
	}

	listResp := srv.HandleMessage(context.Background(), map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/list",
	})
	listRes := listResp["result"].(map[string]any)
	toolList := listRes["tools"].([]map[string]any)
	if len(toolList) != 6 {
		t.Fatalf("expected 6 MCP tools, got %d", len(toolList))
	}
}

func TestMCPInspectAndProbeTools(t *testing.T) {
	html := `<!doctype html><html lang="pt-BR"><head><title>Scan Test</title></head><body>
		<div class="page-item-detail"><a href="/manga/one/">One</a><img src="/1.jpg"/></div>
		<div class="page-item-detail"><a href="/manga/two/">Two</a><img src="/2.jpg"/></div>
		<div class="page-item-detail"><a href="/manga/three/">Three</a><img src="/3.jpg"/></div>
		<script src="/wp-content/themes/madara/app.js"></script>
	</body></html>`

	client := &stubClient{
		handler: func(req pekodex.HTTPRequest) (*pekodex.HTTPResponse, error) {
			return &pekodex.HTTPResponse{
				StatusCode: 200,
				FinalURL:   req.URL,
				Headers:    map[string]string{"content-type": "text/html"},
				Body:       html,
			}, nil
		},
	}

	srv := NewServer("", client)

	// Test stdio streaming end-to-end
	inBuf := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"pekodex_inspect_site","arguments":{"url":"https://scan.test"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"pekodex_probe_url","arguments":{"url":"https://scan.test","expression":"div.page-item-detail a::text","responseType":"html"}}}`,
	}, "\n") + "\n"

	var outBuf bytes.Buffer
	if err := srv.ServeStdio(context.Background(), strings.NewReader(inBuf), &outBuf); err != nil {
		t.Fatalf("ServeStdio failed: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(outBuf.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 JSON-RPC responses, got %d: %s", len(lines), outBuf.String())
	}

	var resp1 map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &resp1); err != nil {
		t.Fatalf("invalid JSON response 1: %v", err)
	}
	text1 := resp1["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(text1, `"detectedTheme": "madara"`) {
		t.Fatalf("expected madara theme detection, got: %s", text1)
	}

	var resp2 map[string]any
	if err := json.Unmarshal([]byte(lines[1]), &resp2); err != nil {
		t.Fatalf("invalid JSON response 2: %v", err)
	}
	text2 := resp2["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(text2, `"matchCount": 3`) {
		t.Fatalf("expected matchCount 3, got: %s", text2)
	}
}
