package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/itconnect-ai/briefmap/internal/format"
	"github.com/itconnect-ai/briefmap/internal/store"
	"github.com/itconnect-ai/briefmap/internal/telemetry"
	"github.com/itconnect-ai/briefmap/internal/tokens"
)

const serverInstructions = `Use briefmap for token-efficient Progressive Disclosure over local documentation folders:
1. Orient with briefmap_map or briefmap_changes (use since_rev for exact diffs).
2. Locate relevant sections with briefmap_search (supports YAML frontmatter 'where' filters, sort='recent', since_days).
3. Inspect heading structure and per-section token sizes with briefmap_outline (use tail for chronological logs) BEFORE reading.
4. Load only needed sections via briefmap_read with max_tokens (use tail:true for latest entries in append-only logs).
5. Check editing impact via briefmap_links and apply safe edits via briefmap_patch using expected_hash from briefmap_read.`

// Server serves briefmap tools over MCP JSON-RPC 2.0 (stdio and Streamable HTTP).
type Server struct {
	Store     *store.Store
	Version   string
	LogUsage  bool
	AutoSync  bool // If false (e.g. embedded watcher active), skip pre-query full walk
	AuthToken string
	mu        sync.Mutex
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type toolSpec struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

// ServeStdio reads newline-delimited JSON-RPC 2.0 messages from r and writes responses to w.
func (s *Server) ServeStdio(ctx context.Context, r io.Reader, w io.Writer) error {
	br := bufio.NewReaderSize(r, 1024*1024)
	var writeMu sync.Mutex

	for {
		select {
		case <-ctx.Done():
			return nil
		default:
		}
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			trimmed := strings.TrimSpace(string(line))
			if trimmed != "" {
				resp := s.HandleJSON([]byte(trimmed))
				if resp != nil {
					b, merr := json.Marshal(resp)
					if merr == nil {
						writeMu.Lock()
						_, _ = w.Write(append(b, '\n'))
						writeMu.Unlock()
					}
				}
			}
		}
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
	}
}

// ServeHTTP serves Streamable HTTP MCP at POST /mcp and health status at GET /health.
func (s *Server) ServeHTTP(ctx context.Context, addr string) error {
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":  "ok",
			"version": s.Version,
			"root":    s.Store.RootDir,
			"rev":     s.Store.CurrentRev(),
		})
	})
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if s.AuthToken != "" {
			got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			if got != s.AuthToken {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 4*1024*1024))
		if err != nil {
			http.Error(w, "read body failed", http.StatusBadRequest)
			return
		}
		resp := s.HandleJSON(body)
		if resp == nil {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	})

	srv := &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}

// HandleJSON parses and dispatches a single JSON-RPC 2.0 request.
// Returns nil for notifications (requests with no id).
func (s *Server) HandleJSON(raw []byte) *rpcResponse {
	var req rpcRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return &rpcResponse{
			JSONRPC: "2.0",
			Error:   &rpcError{Code: -32700, Message: "parse error: " + err.Error()},
		}
	}
	isNotification := len(req.ID) == 0 || string(req.ID) == "null"

	switch req.Method {
	case "initialize":
		proto := "2025-03-26"
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if json.Unmarshal(req.Params, &p) == nil && p.ProtocolVersion != "" {
			proto = p.ProtocolVersion
		}
		return &rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": proto,
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]any{"name": "briefmap", "version": s.Version},
				"instructions":    serverInstructions,
			},
		}

	case "notifications/initialized", "notifications/cancelled":
		return nil

	case "ping":
		return &rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}

	case "tools/list":
		return &rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{"tools": toolDefinitions()},
		}

	case "tools/call":
		var call struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &call); err != nil {
			return &rpcResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &rpcError{Code: -32602, Message: "invalid params: " + err.Error()},
			}
		}
		text, isErr := s.callTool(call.Name, call.Arguments)
		return &rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"content": []map[string]any{{"type": "text", "text": text}},
				"isError": isErr,
			},
		}

	default:
		if isNotification {
			return nil
		}
		return &rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32601, Message: "method not found: " + req.Method},
		}
	}
}

func (s *Server) ensureSynced() {
	if !s.AutoSync {
		return
	}
	_, _ = s.Store.Sync(false)
}

func (s *Server) logCall(cmd, target, rendered string, baseline int, start time.Time) {
	if !s.LogUsage {
		return
	}
	_ = telemetry.Append(s.Store.UsageLogPath(), telemetry.Entry{
		Command:        "mcp:" + cmd,
		Target:         target,
		ReturnedTokens: tokens.Estimate(rendered),
		BaselineTokens: baseline,
		DurationMs:     time.Since(start).Milliseconds(),
	})
}

func (s *Server) callTool(name string, args map[string]any) (string, bool) {
	start := time.Now()
	if args == nil {
		args = map[string]any{}
	}
	mode := strArg(args, "format", "agent")

	s.mu.Lock()
	defer s.mu.Unlock()

	switch name {
	case "briefmap_map":
		s.ensureSynced()
		rep, err := s.Store.Map(intArg(args, "folders", 12), intArg(args, "hubs", 10), intArg(args, "recent", 8))
		if err != nil {
			return err.Error(), true
		}
		out := format.RenderMap(rep, mode)
		s.logCall("map", "", out, 0, start)
		return out, false

	case "briefmap_changes":
		s.ensureSynced()
		rep, err := s.Store.Changes(
			int64(intArg(args, "since_rev", 0)),
			intArg(args, "since_hours", 24),
			intArg(args, "limit", 15),
			boolArg(args, "include_archive", false),
		)
		if err != nil {
			return err.Error(), true
		}
		out := format.RenderChanges(rep, mode)
		base := 0
		for _, it := range rep.Items {
			base += it.EstTokens
		}
		s.logCall("changes", rep.SinceLabel, out, base, start)
		return out, false

	case "briefmap_search":
		s.ensureSynced()
		query := strArg(args, "query", "")
		where := mapStrArg(args, "where")
		tag := strArg(args, "tag", "")
		dirPref := strArg(args, "dir_prefix", "")
		after := strArg(args, "after", "")
		before := strArg(args, "before", "")
		sinceDays := intArg(args, "since_days", 0)
		if query == "" && len(where) == 0 && tag == "" && dirPref == "" && after == "" && before == "" && sinceDays <= 0 {
			return "provide query or at least one filter (where, tag, dir_prefix, after, before, since_days)", true
		}
		res, err := s.Store.Search(store.SearchOptions{
			Query:          query,
			Where:          where,
			Tag:            tag,
			DirPrefix:      dirPref,
			IncludeArchive: boolArg(args, "include_archive", false),
			IncludeDups:    boolArg(args, "include_dups", false),
			Sort:           strArg(args, "sort", "relevance"),
			SinceDays:      sinceDays,
			AfterDate:      after,
			BeforeDate:     before,
			Semantic:       boolArg(args, "semantic", false),
			SemanticModel:  strArg(args, "model", ""),
			Limit:          intArg(args, "limit", 10),
			BudgetTokens:   intArg(args, "budget", 600),
		})
		if err != nil {
			return err.Error(), true
		}
		out := format.RenderSearch(res, mode)
		s.logCall("search", query, out, res.BaselineTokens, start)
		return out, false

	case "briefmap_outline":
		s.ensureSynced()
		doc := strArg(args, "doc", "")
		if doc == "" {
			return "missing required argument: doc", true
		}
		rep, err := s.Store.OutlineWithOptions(doc, store.OutlineOptions{
			Tail:  intArg(args, "tail", 0),
			Limit: intArg(args, "limit", 0),
			All:   boolArg(args, "all", false),
		})
		if err != nil {
			return err.Error(), true
		}
		out := format.RenderOutline(rep, mode)
		s.logCall("outline", rep.RelPath, out, rep.EstTokens, start)
		return out, false

	case "briefmap_read":
		s.ensureSynced()
		target := strArg(args, "target", "")
		if target == "" {
			return "missing required argument: target (e.g. 'path/to/doc.md#slug')", true
		}
		res, err := s.Store.Read(target, store.ReadOptions{
			MaxTokens:  intArg(args, "max_tokens", 800),
			Cursor:     intArg(args, "cursor", 0),
			Tail:       boolArg(args, "tail", false),
			TailLines:  intArg(args, "tail_lines", 0),
			AroundLine: intArg(args, "around_line", 0),
			Shallow:    boolArg(args, "shallow", false),
			StartLine:  intArg(args, "start_line", 0),
			EndLine:    intArg(args, "end_line", 0),
		})
		if err != nil {
			return err.Error(), true
		}
		out := format.RenderRead(res, mode)
		s.logCall("read", target, out, res.DocTotalTokens, start)
		return out, false

	case "briefmap_links":
		s.ensureSynced()
		doc := strArg(args, "doc", "")
		if doc == "" {
			return "missing required argument: doc", true
		}
		rep, err := s.Store.Links(doc, intArg(args, "hops", 1), boolArg(args, "include_archive", false), intArg(args, "limit", 15))
		if err != nil {
			return err.Error(), true
		}
		out := format.RenderLinks(rep, mode)
		s.logCall("links", rep.RelPath, out, rep.EstTokens, start)
		return out, false

	case "briefmap_audit":
		s.ensureSynced()
		rep, err := s.Store.Audit(intArg(args, "top", 10))
		if err != nil {
			return err.Error(), true
		}
		out := format.RenderAudit(rep, mode)
		s.logCall("audit", "", out, 0, start)
		return out, false

	case "briefmap_patch":
		target := strArg(args, "target", "")
		if target == "" {
			return "missing required argument: target", true
		}
		res, err := s.Store.Patch(store.PatchOptions{
			Target:       target,
			ExpectedHash: strArg(args, "expected_hash", ""),
			Mode:         strArg(args, "mode", "replace"),
			Shallow:      boolArg(args, "shallow", false),
			Content:      strArg(args, "content", ""),
			Force:        boolArg(args, "force", false),
		})
		if err != nil {
			return err.Error(), true
		}
		out := format.RenderPatch(res, mode)
		s.logCall("patch", target, out, res.OldTokens, start)
		return out, false

	default:
		return fmt.Sprintf("unknown tool: %s", name), true
	}
}

func toolDefinitions() []toolSpec {
	return []toolSpec{
		{
			Name:        "briefmap_map",
			Description: "Show a compact workspace map: active folders, top backlink hub docs, and recently updated files.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"folders": map[string]any{"type": "integer", "description": "Max top-level folders (default 12)"},
					"hubs":    map[string]any{"type": "integer", "description": "Max hub documents (default 10)"},
					"recent":  map[string]any{"type": "integer", "description": "Max recently updated docs (default 8)"},
					"format":  map[string]any{"type": "string", "enum": []string{"agent", "json"}},
				},
			},
		},
		{
			Name:        "briefmap_changes",
			Description: "Show changed files and changed section headings since a revision (since_rev) or within recent hours (since_hours).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"since_rev":       map[string]any{"type": "integer", "description": "Return exact revision diffs after this rev"},
					"since_hours":     map[string]any{"type": "integer", "description": "Fallback time window in hours when since_rev is omitted (default 24)"},
					"limit":           map[string]any{"type": "integer", "description": "Max changed items (default 25)"},
					"include_archive": map[string]any{"type": "boolean"},
					"format":          map[string]any{"type": "string", "enum": []string{"agent", "json"}},
				},
			},
		},
		{
			Name:        "briefmap_search",
			Description: "Hybrid bilingual (EN + CJK/Korean) search returning ranked section anchors (doc#slug), modified dates, token sizes, and 1-line snippets within token budget.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"query":           map[string]any{"type": "string", "description": "Search query; supports inline operators like mod:>=2026-12-01, after:YYYY-MM-DD, status:active"},
					"where":           map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}, "description": "YAML frontmatter key/value filters, e.g. {\"status\":\"active\"}"},
					"tag":             map[string]any{"type": "string"},
					"dir_prefix":      map[string]any{"type": "string"},
					"sort":            map[string]any{"type": "string", "enum": []string{"relevance", "recent"}},
					"since_days":      map[string]any{"type": "integer", "description": "Only docs modified within last N days"},
					"after":           map[string]any{"type": "string", "description": "Only docs modified on/after YYYY-MM-DD"},
					"before":          map[string]any{"type": "string", "description": "Only docs modified on/before YYYY-MM-DD"},
					"semantic":        map[string]any{"type": "boolean", "description": "Opt-in Layer-2 semantic vector RRF fusion (requires prior `briefmap embed`)"},
					"model":           map[string]any{"type": "string", "description": "Optional embedding model override when semantic=true"},
					"limit":           map[string]any{"type": "integer", "description": "Max hits (default 10)"},
					"budget":          map[string]any{"type": "integer", "description": "Token budget cap (default 600)"},
					"include_archive": map[string]any{"type": "boolean"},
					"format":          map[string]any{"type": "string", "enum": []string{"agent", "json"}},
				},
			},
		},
		{
			Name:        "briefmap_outline",
			Description: "Inspect frontmatter, heading hierarchy with per-section token sizes, newer referencing docs, and backlinks BEFORE reading body text.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"doc"},
				"properties": map[string]any{
					"doc":    map[string]any{"type": "string", "description": "Relative document path or filename stem"},
					"tail":   map[string]any{"type": "integer", "description": "Show only the last N sections (ideal for chronological logs)"},
					"limit":  map[string]any{"type": "integer", "description": "Show only the first N sections"},
					"all":    map[string]any{"type": "boolean", "description": "Show all sections without compact middle elision"},
					"format": map[string]any{"type": "string", "enum": []string{"agent", "json"}},
				},
			},
		},
		{
			Name:        "briefmap_read",
			Description: "Read a single section (doc#slug) or line range under a strict max_tokens cap with section_hash and cursor pagination. Set tail:true for latest entries in logs.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"target"},
				"properties": map[string]any{
					"target":      map[string]any{"type": "string", "description": "Document or section anchor, e.g. 'specs/auth.md#token-refresh'"},
					"max_tokens":  map[string]any{"type": "integer", "description": "Strict token ceiling (default 800)"},
					"tail":        map[string]any{"type": "boolean", "description": "Read from the bottom/end of the section or file"},
					"tail_lines":  map[string]any{"type": "integer", "description": "Read up to last N lines (implies tail:true)"},
					"around_line": map[string]any{"type": "integer", "description": "Jump straight to 1-based hit line (e.g. from search hit:L584) and read surrounding context"},
					"cursor":      map[string]any{"type": "integer", "description": "1-based line cursor to continue reading"},
					"shallow":    map[string]any{"type": "boolean", "description": "Read only direct section body without child headings"},
					"start_line": map[string]any{"type": "integer"},
					"end_line":   map[string]any{"type": "integer"},
					"format":     map[string]any{"type": "string", "enum": []string{"agent", "json"}},
				},
			},
		},
		{
			Name:        "briefmap_links",
			Description: "Inspect outgoing links, active backlinks (editing blast radius), duplicates, and optional 2-hop graph neighbors.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"doc"},
				"properties": map[string]any{
					"doc":             map[string]any{"type": "string"},
					"hops":            map[string]any{"type": "integer", "description": "1 or 2 (default 1)"},
					"limit":           map[string]any{"type": "integer", "description": "Max links per list (default 15, 0 = all)"},
					"include_archive": map[string]any{"type": "boolean"},
					"format":          map[string]any{"type": "string", "enum": []string{"agent", "json"}},
				},
			},
		},
		{
			Name:        "briefmap_audit",
			Description: "Diagnose workspace token volume, archive/duplicate waste, oversized sections, and link health.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"top":    map[string]any{"type": "integer", "description": "Top-N entries per category (default 10)"},
					"format": map[string]any{"type": "string", "enum": []string{"agent", "json"}},
				},
			},
		},
		{
			Name:        "briefmap_patch",
			Description: "Safely replace or append to a section using expected_hash from briefmap_read to prevent concurrent multi-agent overwrites.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"target", "content", "expected_hash"},
				"properties": map[string]any{
					"target":        map[string]any{"type": "string", "description": "Document or section anchor, e.g. 'logs/2026-12.md#updates'"},
					"expected_hash": map[string]any{"type": "string", "description": "section_hash returned by briefmap_read"},
					"mode":          map[string]any{"type": "string", "enum": []string{"replace", "append"}, "description": "replace (default) or append to end of section"},
					"content":       map[string]any{"type": "string", "description": "New or appended markdown content"},
					"shallow":       map[string]any{"type": "boolean"},
					"format":        map[string]any{"type": "string", "enum": []string{"agent", "json"}},
				},
			},
		},
	}
}

func strArg(m map[string]any, key, def string) string {
	v, ok := m[key]
	if !ok || v == nil {
		return def
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}

func intArg(m map[string]any, key string, def int) int {
	v, ok := m[key]
	if !ok || v == nil {
		return def
	}
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case int64:
		return int(n)
	default:
		return def
	}
}

func boolArg(m map[string]any, key string, def bool) bool {
	v, ok := m[key]
	if !ok || v == nil {
		return def
	}
	if b, ok := v.(bool); ok {
		return b
	}
	return def
}

func mapStrArg(m map[string]any, key string) map[string]string {
	v, ok := m[key]
	if !ok || v == nil {
		return nil
	}
	raw, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	out := make(map[string]string, len(raw))
	for k, val := range raw {
		out[k] = fmt.Sprint(val)
	}
	return out
}
