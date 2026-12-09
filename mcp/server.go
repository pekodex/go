package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	pekodex "github.com/pekodex/go"
	"github.com/pekodex/go/tools"
)

const ProtocolVersion = "2024-11-05"

// Server implements a Model Context Protocol (MCP) JSON-RPC 2.0 stdio server
// exposing Pekodex site inspection, selector probing, validation, live testing,
// preset discovery, and documentation generation tools.
type Server struct {
	SourcesDir string
	HTTPClient pekodex.HTTPClient
}

// NewServer creates a new MCP server bound to sourcesDir.
func NewServer(sourcesDir string, httpClient pekodex.HTTPClient) *Server {
	if sourcesDir == "" {
		sourcesDir = "sources"
	}
	return &Server{
		SourcesDir: sourcesDir,
		HTTPClient: httpClient,
	}
}

type rpcRequest struct {
	JSONRPC string         `json:"jsonrpc"`
	ID      any            `json:"id,omitempty"`
	Method  string         `json:"method"`
	Params  map[string]any `json:"params,omitempty"`
}

// ServeStdio reads newline-delimited JSON-RPC messages from in and writes responses to out.
func (s *Server) ServeStdio(ctx context.Context, in io.Reader, out io.Writer) error {
	scanner := bufio.NewScanner(in)
	// Allow large JSON-RPC payloads (up to 8 MiB).
	scanner.Buffer(make([]byte, 64*1024), 8*1024*1024)
	enc := json.NewEncoder(out)
	enc.SetEscapeHTML(false)

	for scanner.Scan() {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var req map[string]any
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			_ = enc.Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      nil,
				"error": map[string]any{
					"code":    -32700,
					"message": "Parse error: " + err.Error(),
				},
			})
			continue
		}
		resp := s.HandleMessage(ctx, req)
		if resp != nil {
			if err := enc.Encode(resp); err != nil {
				return err
			}
		}
	}
	return scanner.Err()
}

// HandleMessage processes a single JSON-RPC 2.0 request or notification.
// Returns nil for notifications (no "id" field).
func (s *Server) HandleMessage(ctx context.Context, msg map[string]any) map[string]any {
	id, hasID := msg["id"]
	method, _ := msg["method"].(string)
	params, _ := msg["params"].(map[string]any)
	if params == nil {
		params = map[string]any{}
	}

	if !hasID {
		return nil
	}

	switch method {
	case "initialize":
		return okResponse(id, map[string]any{
			"protocolVersion": ProtocolVersion,
			"capabilities": map[string]any{
				"tools": map[string]any{},
			},
			"serverInfo": map[string]any{
				"name":    "pekodex-mcp",
				"version": "0.1.0",
			},
		})
	case "ping":
		return okResponse(id, map[string]any{})
	case "tools/list":
		return okResponse(id, map[string]any{
			"tools": s.ToolDefinitions(),
		})
	case "tools/call":
		name, _ := params["name"].(string)
		args, _ := params["arguments"].(map[string]any)
		if args == nil {
			args = map[string]any{}
		}
		result, err := s.CallTool(ctx, name, args)
		if err != nil {
			return okResponse(id, map[string]any{
				"isError": true,
				"content": []map[string]any{
					{"type": "text", "text": err.Error()},
				},
			})
		}
		encoded, _ := json.MarshalIndent(result, "", "  ")
		return okResponse(id, map[string]any{
			"isError": false,
			"content": []map[string]any{
				{"type": "text", "text": string(encoded)},
			},
		})
	default:
		return errResponse(id, -32601, "Method not found: "+method)
	}
}

// ToolDefinitions returns the MCP schema definitions for all registered Pekodex tools.
func (s *Server) ToolDefinitions() []map[string]any {
	return []map[string]any{
		{
			"name":        "pekodex_inspect_site",
			"description": "Fetches a manga site URL and diagnoses WAF/Cloudflare protection, CMS theme (Madara, MangaThemesia, ZeistManga, Keyoapp), recommended preset, embedded JSON data (__NEXT_DATA__, ts_reader), API endpoints, repeating DOM card containers, and pagination selectors.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"url": map[string]any{"type": "string", "description": "Target manga site URL"},
					"headers": map[string]any{
						"type":                 "object",
						"additionalProperties": map[string]any{"type": "string"},
						"description":          "Optional extra HTTP request headers",
					},
				},
				"required": []string{"url"},
			},
		},
		{
			"name":        "pekodex_probe_url",
			"description": "Fetches a URL and tests a Pekodex CSS selector (HTML, supports ::text, ::attr(name), ::html) or JSONPath (JSON) expression live, returning match count and sample values.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"url":          map[string]any{"type": "string"},
					"expression":   map[string]any{"type": "string", "description": "CSS selector (e.g. 'div.bsx a::attr(href)') or JSONPath (e.g. '$.data[*].id')"},
					"responseType": map[string]any{"type": "string", "enum": []string{"html", "json"}, "default": "html"},
					"method":       map[string]any{"type": "string", "default": "GET"},
					"limit":        map[string]any{"type": "integer", "default": 5},
				},
				"required": []string{"url", "expression"},
			},
		},
		{
			"name":        "pekodex_validate_manifest",
			"description": "Validates a Pekodex v1 source manifest from a file path or raw JSON object (resolving extends inheritance, required operations, pagination config, and template syntax).",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"path":        map[string]any{"type": "string", "description": "Path to a manifest JSON file on disk"},
					"manifest":    map[string]any{"type": "object", "description": "Raw manifest JSON object (alternative to path)"},
					"presetsDir":  map[string]any{"type": "string", "description": "Optional base directory for resolving extends presets"},
				},
			},
		},
		{
			"name":        "pekodex_test_source_live",
			"description": "Runs an end-to-end live pipeline against a Pekodex manifest file: popular/latest -> details -> chapters -> pages -> image HEAD check.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"path":           map[string]any{"type": "string", "description": "Path to the Pekodex manifest JSON file"},
					"presetsDir":     map[string]any{"type": "string"},
					"language":       map[string]any{"type": "string", "description": "Optional language override (e.g. pt-BR, en)"},
					"checkImageHead": map[string]any{"type": "boolean", "default": true},
				},
				"required": []string{"path"},
			},
		},
		{
			"name":        "pekodex_list_presets",
			"description": "Lists available shared theme presets (such as presets/madara.json and presets/mangathemesia.json) and their supported operations.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"presetsDir": map[string]any{"type": "string", "description": "Optional path to presets directory"},
				},
			},
		},
		{
			"name":        "pekodex_generate_source_doc",
			"description": "Generates concise Markdown documentation for a Pekodex source manifest, optionally writing it to a file.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"path":       map[string]any{"type": "string", "description": "Path to the manifest JSON file"},
					"outputPath": map[string]any{"type": "string", "description": "Optional output Markdown file path"},
					"presetsDir": map[string]any{"type": "string"},
				},
				"required": []string{"path"},
			},
		},
	}
}

// CallTool dispatches a named MCP tool call.
func (s *Server) CallTool(ctx context.Context, name string, args map[string]any) (any, error) {
	switch name {
	case "pekodex_inspect_site":
		rawURL, _ := args["url"].(string)
		if strings.TrimSpace(rawURL) == "" {
			return nil, fmt.Errorf("missing required parameter 'url'")
		}
		var headers map[string]string
		if rawHdrs, ok := args["headers"].(map[string]any); ok {
			headers = map[string]string{}
			for k, v := range rawHdrs {
				headers[k] = fmt.Sprint(v)
			}
		}
		return tools.InspectSite(ctx, rawURL, s.HTTPClient, headers)

	case "pekodex_probe_url":
		rawURL, _ := args["url"].(string)
		expr, _ := args["expression"].(string)
		if strings.TrimSpace(rawURL) == "" || strings.TrimSpace(expr) == "" {
			return nil, fmt.Errorf("missing required parameters 'url' and 'expression'")
		}
		respType, _ := args["responseType"].(string)
		if respType == "" {
			respType = "html"
		}
		method, _ := args["method"].(string)
		if method == "" {
			method = "GET"
		}
		limit := 5
		if f, ok := args["limit"].(float64); ok && f > 0 {
			limit = int(f)
		}
		return tools.ProbeURL(ctx, rawURL, expr, respType, method, nil, limit, s.HTTPClient)

	case "pekodex_validate_manifest":
		presetsDir, _ := args["presetsDir"].(string)
		if presetsDir == "" {
			presetsDir = s.SourcesDir
		}
		if p, ok := args["path"].(string); ok && strings.TrimSpace(p) != "" {
			res := pekodex.ValidateFile(p, presetsDir)
			return formatValidationResult(res), nil
		}
		if m, ok := args["manifest"].(map[string]any); ok {
			res := pekodex.ValidateMap(m, func(ref string) (map[string]any, error) {
				full := filepath.Join(presetsDir, ref)
				data, err := os.ReadFile(full)
				if err != nil {
					return nil, err
				}
				var out map[string]any
				if err := json.Unmarshal(data, &out); err != nil {
					return nil, err
				}
				return out, nil
			}, "<inline>")
			return formatValidationResult(res), nil
		}
		return nil, fmt.Errorf("provide either 'path' or 'manifest'")

	case "pekodex_test_source_live":
		p, _ := args["path"].(string)
		if strings.TrimSpace(p) == "" {
			return nil, fmt.Errorf("missing required parameter 'path'")
		}
		presetsDir, _ := args["presetsDir"].(string)
		if presetsDir == "" {
			presetsDir = s.SourcesDir
		}
		lang, _ := args["language"].(string)
		checkHead := true
		if b, ok := args["checkImageHead"].(bool); ok {
			checkHead = b
		}
		return tools.TestFileLive(ctx, p, presetsDir, lang, s.HTTPClient, checkHead), nil

	case "pekodex_list_presets":
		dir, _ := args["presetsDir"].(string)
		if dir == "" {
			dir = filepath.Join(s.SourcesDir, "presets")
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return map[string]any{"presetsDir": dir, "presets": []any{}}, nil
		}
		var presets []map[string]any
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			full := filepath.Join(dir, e.Name())
			data, err := os.ReadFile(full)
			if err != nil {
				continue
			}
			var decoded map[string]any
			if err := json.Unmarshal(data, &decoded); err != nil {
				continue
			}
			var opNames []string
			if ops, ok := decoded["operations"].(map[string]any); ok {
				for k := range ops {
					opNames = append(opNames, k)
				}
				sort.Strings(opNames)
			}
			presets = append(presets, map[string]any{
				"file":        e.Name(),
				"path":        full,
				"extendsRef":  "presets/" + e.Name(),
				"id":          decoded["id"],
				"name":        decoded["name"],
				"operations":  opNames,
			})
		}
		return map[string]any{
			"presetsDir": dir,
			"count":      len(presets),
			"presets":    presets,
		}, nil

	case "pekodex_generate_source_doc":
		p, _ := args["path"].(string)
		if strings.TrimSpace(p) == "" {
			return nil, fmt.Errorf("missing required parameter 'path'")
		}
		outPath, _ := args["outputPath"].(string)
		presetsDir, _ := args["presetsDir"].(string)
		if presetsDir == "" {
			presetsDir = s.SourcesDir
		}
		md, err := tools.GenerateForFile(p, outPath, presetsDir, nil)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"path":       p,
			"outputPath": outPath,
			"markdown":   md,
		}, nil

	default:
		return nil, fmt.Errorf("unknown tool: %s", name)
	}
}

func formatValidationResult(res pekodex.ValidationResult) map[string]any {
	return map[string]any{
		"valid":        res.IsValid(),
		"sourcePath":   res.SourcePath,
		"sourceId":     res.SourceID,
		"errorCount":   len(res.Errors()),
		"warningCount": len(res.Warnings()),
		"issues":       res.Issues,
	}
}

func okResponse(id any, result any) map[string]any {
	return map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"result":  result,
	}
}

func errResponse(id any, code int, message string) map[string]any {
	return map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"error": map[string]any{
			"code":    code,
			"message": message,
		},
	}
}
