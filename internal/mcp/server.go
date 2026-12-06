package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/kaeawc/krit/internal/cli/scan"
	"github.com/kaeawc/krit/internal/config"
	"github.com/kaeawc/krit/internal/gradlemodel"
	"github.com/kaeawc/krit/internal/jsonrpc"
	"github.com/kaeawc/krit/internal/logger"
	"github.com/kaeawc/krit/internal/pipeline"
	"github.com/kaeawc/krit/internal/projectroot"
	"github.com/kaeawc/krit/internal/scanner"
)

// protocolVersion is the latest MCP protocol revision this server speaks.
// It is the version returned to clients that omit `protocolVersion` or that
// request a version the server does not recognize. Per the MCP spec
// (https://modelcontextprotocol.io/specification/2025-06-18/basic/lifecycle),
// when the server doesn't support the client's requested version it MUST
// respond with another version it supports, and SHOULD pick the latest.
const protocolVersion = "2024-11-05"

// supportedProtocolVersions enumerates every MCP revision this server can
// speak with a client, ordered newest-first. Per the spec, if the client
// requests one of these we MUST echo it back; otherwise we respond with
// protocolVersion (the latest). Add a new revision here when wire-level
// compatibility is verified; do not just bump protocolVersion or older
// clients will be told to disconnect.
var supportedProtocolVersions = []string{
	"2024-11-05",
}

// negotiateProtocolVersion picks the server-side response for the client's
// requested protocolVersion. Empty client version (field omitted) is
// treated as "client did not negotiate" and gets the server default.
// Returns the version to send back.
func negotiateProtocolVersion(clientVersion string) string {
	if clientVersion == "" {
		return protocolVersion
	}
	for _, v := range supportedProtocolVersions {
		if v == clientVersion {
			return v
		}
	}
	return protocolVersion
}

// Server implements an MCP server over stdio using JSON-RPC 2.0.
type Server struct {
	reader *bufio.Reader
	writer io.Writer
	mu     sync.Mutex // protects writes

	// analyzer wraps the pipeline Parse → Dispatch path for single-buffer
	// analysis (analyze, suggest_fixes, inspect_types tools). Path-based
	// tools (analyze_project) still reuse analyzer.Dispatcher for the
	// per-file dispatch loop because DispatchPhase expects the full
	// IndexResult state they don't need.
	analyzer *pipeline.SingleFileAnalyzer

	// rootAnalyzers holds one analyzer per marked project root, so a
	// dispatcher's root is set once and no request reads another's (#2246).
	// analyzer stays unrooted and serves requests under no marker.
	rootAnalyzersMu sync.Mutex
	rootAnalyzers   map[string]*pipeline.SingleFileAnalyzer

	// workspace memoizes parsed files across tool invocations so repeated
	// calls on identical content (a common pattern when a client chains
	// analyze → fix → inspect) don't re-run tree-sitter every time.
	workspace *pipeline.WorkspaceState

	// Verbose gates informational log output.
	Verbose bool

	// log routes lifecycle/error messages. NewServer sets a stderr
	// text-handler at Info level; SetLogger lets tests inject a
	// logger.Capture to assert on emitted records.
	log            logger.Logger
	firNoticeMu    sync.Mutex
	firNoticeKeys  map[string]struct{}
	firNoticeCheck func(context.Context, []string, *config.Config) error
}

func (s *Server) firNoticeFor(paths []string, configPath string) {
	if len(paths) == 0 {
		paths = []string{"."}
	}
	root := paths[0]
	if modelDir := gradlemodel.Discover(root); modelDir != "" {
		root = filepath.Dir(filepath.Dir(modelDir))
	}
	root, _ = filepath.Abs(root)
	if configPath != "" {
		configPath, _ = filepath.Abs(configPath)
	} else {
		for dir := root; ; dir = filepath.Dir(dir) {
			for _, name := range []string{"krit.yml", ".krit.yml"} {
				candidate := filepath.Join(dir, name)
				if _, err := os.Stat(candidate); err == nil {
					configPath = candidate
					break
				}
			}
			if configPath != "" || filepath.Dir(dir) == dir {
				break
			}
		}
	}
	key := root + "\x00" + configPath
	s.firNoticeMu.Lock()
	if s.firNoticeKeys == nil {
		s.firNoticeKeys = make(map[string]struct{})
	}
	if _, ok := s.firNoticeKeys[key]; ok {
		s.firNoticeMu.Unlock()
		return
	}
	s.firNoticeKeys[key] = struct{}{}
	s.firNoticeMu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cfg, err := config.LoadAndMergeDefaults(configPath, paths...)
		if err == nil {
			check := s.firNoticeCheck
			if check == nil {
				check = scan.NoticeFIRPreflight
			}
			err = check(ctx, paths, cfg)
		}
		if err != nil && ctx.Err() == nil {
			s.log.Warn("FIR unavailable; using Go-only analysis: " + err.Error())
		}
	}()
}

// logInfo logs an informational message gated behind s.Verbose. Preserves
// the printf-style call shape; one short string per record fits the
// existing call sites without restructuring them.
func (s *Server) logInfo(format string, args ...interface{}) {
	if s.Verbose {
		s.log.Info(fmt.Sprintf(format, args...))
	}
}

// SetLogger overrides the default Logger. Intended for tests to inject
// logger.NewCapture so emitted records are observable.
func (s *Server) SetLogger(l logger.Logger) { s.log = l }

// NewServer creates a new MCP server reading from reader and writing to writer.
func NewServer(reader *bufio.Reader, writer io.Writer) *Server {
	return &Server{
		reader:    reader,
		writer:    writer,
		workspace: pipeline.NewWorkspaceState(""),
		log:       logger.New(logger.Config{Format: logger.FormatText, Level: slog.LevelInfo}),
	}
}

// Run reads and dispatches MCP messages until EOF or exit.
func (s *Server) Run() {
	s.buildDispatcher()

	for {
		msg, err := jsonrpc.ReadMessageNDJSON(s.reader)
		if err != nil {
			if errors.Is(err, io.EOF) {
				s.logInfo("EOF on stdin, exiting")
				return
			}
			s.log.Error("read error", "err", err)
			return
		}

		var req Request
		if err := json.Unmarshal(msg, &req); err != nil {
			s.log.Warn("invalid JSON-RPC message", "err", err)
			continue
		}

		s.handleMessage(&req)
	}
}

// buildDispatcher constructs the shared single-file analyzer. Delegates
// rule discovery and dispatcher construction to the pipeline package so
// the LSP, MCP, and CLI entry points share one source of truth for the
// active rule set.
func (s *Server) buildDispatcher() {
	s.analyzer = pipeline.NewSingleFileAnalyzer(nil, nil)
	s.logInfo("dispatcher: %d active rules", len(s.analyzer.ActiveRules))
}

// sendResponse sends a JSON-RPC 2.0 response via the shared transport.
//
// Notifications (JSON-RPC 2.0 messages with no `id` member) MUST NOT receive
// a response. The dispatcher routes notifications through the same per-method
// handlers as requests, and several of those handlers unconditionally call
// sendResponse with req.ID — which is nil for notifications. Gating the
// emission here keeps every handler honest without each one needing to repeat
// the nil-id check, and avoids emitting a response with `"id":null` that
// strict clients reject. Mirrors the LSP-side gate in internal/lsp/server.go.
func (s *Server) sendResponse(id interface{}, result interface{}, rpcErr *RPCError) {
	if id == nil {
		return
	}
	jsonrpc.SendResponseNDJSON(s.writer, &s.mu, id, result, rpcErr)
}

// handleMessage dispatches a JSON-RPC request or notification.
func (s *Server) handleMessage(req *Request) {
	switch req.Method {
	case "initialize":
		s.handleInitialize(req)
	case "initialized":
		// Notification, no response needed
		s.logInfo("initialized: server ready")
	case "tools/list":
		s.handleToolsList(req)
	case "tools/call":
		s.handleToolsCall(req)
	case "resources/list":
		s.handleResourcesList(req)
	case "resources/read":
		s.handleResourcesRead(req)
	case "prompts/list":
		s.handlePromptsList(req)
	case "prompts/get":
		s.handlePromptsGet(req)
	default:
		if req.ID != nil {
			s.sendResponse(req.ID, nil, &RPCError{
				Code:    -32601,
				Message: "method not found: " + req.Method,
			})
		}
	}
}

// handleInitialize responds with server capabilities. Negotiates the
// protocol version per the MCP spec: if the client's requested version
// is one we support we echo it back; otherwise we return our latest
// supported version and let the client decide whether to disconnect.
// `initialize` is a request (has an id) in practice; we still gate the
// reply on req.ID != nil so a malformed notification-style initialize
// doesn't produce a stray `"id":null` response.
func (s *Server) handleInitialize(req *Request) {
	var params InitializeParams
	if len(req.Params) > 0 {
		// Best-effort decode: a bad params blob shouldn't break
		// initialize, the spec only requires us to negotiate a
		// version we can speak. An empty/invalid params falls
		// through to the server default.
		_ = json.Unmarshal(req.Params, &params)
	}
	result := InitializeResult{
		ProtocolVersion: negotiateProtocolVersion(params.ProtocolVersion),
		Capabilities: ServerCaps{
			Tools:     &ToolsCap{},
			Resources: &ResourcesCap{},
			Prompts:   &PromptsCap{},
		},
		ServerInfo: ServerInfo{
			Name:    "krit-mcp",
			Version: "0.0.1",
		},
	}
	if req.ID == nil {
		return
	}
	s.sendResponse(req.ID, result, nil)
}

// handleToolsList returns the list of available tools.
func (s *Server) handleToolsList(req *Request) {
	if req.ID == nil {
		// JSON-RPC 2.0 notifications (no id) must not get a
		// response, even for known methods. Drop silently.
		return
	}
	result := ToolsListResult{
		Tools: toolDefinitions(),
	}
	s.sendResponse(req.ID, result, nil)
}

// handleToolsCall dispatches a tool call.
func (s *Server) handleToolsCall(req *Request) {
	if req.ID == nil {
		// Notification form is meaningless for tools/call (the
		// client wants a result); drop silently rather than
		// emitting a stray `"id":null` response.
		return
	}
	var params ToolCallParams
	if err := json.Unmarshal(req.Params, &params); err != nil {
		s.sendResponse(req.ID, nil, &RPCError{
			Code:    -32602,
			Message: "invalid params: " + err.Error(),
		})
		return
	}

	var result ToolResult
	switch params.Name {
	case "analyze":
		result = s.toolAnalyze(params.Arguments)
	case "fix":
		result = s.toolFix(params.Arguments)
	case "rules":
		result = s.toolRules(params.Arguments)
	case "metrics":
		result = s.toolMetrics(params.Arguments)
	case "symbols":
		result = s.toolSymbols(params.Arguments)
	case "types":
		result = s.toolTypes(params.Arguments)
	case "structure":
		result = s.toolStructure(params.Arguments)
	case "snapshot":
		result = s.toolSnapshot(params.Arguments)
	default:
		result = ToolResult{
			Content: []ContentBlock{{Type: "text", Text: "unknown tool: " + params.Name}},
			IsError: true,
		}
	}
	s.sendResponse(req.ID, result, nil)
}

// handleResourcesList returns the list of available resources.
func (s *Server) handleResourcesList(req *Request) {
	if req.ID == nil {
		return
	}
	result := ResourcesListResult{
		Resources: resourceDefinitions(),
	}
	s.sendResponse(req.ID, result, nil)
}

// handleResourcesRead returns the content of a resource.
func (s *Server) handleResourcesRead(req *Request) {
	if req.ID == nil {
		return
	}
	var params ResourceReadParams
	if err := json.Unmarshal(req.Params, &params); err != nil {
		s.sendResponse(req.ID, nil, &RPCError{
			Code:    -32602,
			Message: "invalid params: " + err.Error(),
		})
		return
	}

	content, mimeType, err := readResource(params.URI)
	if err != nil {
		s.sendResponse(req.ID, nil, &RPCError{
			Code:    -32602,
			Message: err.Error(),
		})
		return
	}

	result := ResourceReadResult{
		Contents: []ResourceContent{{
			URI:      params.URI,
			MimeType: mimeType,
			Text:     content,
		}},
	}
	s.sendResponse(req.ID, result, nil)
}

// handlePromptsList returns the list of available prompts.
func (s *Server) handlePromptsList(req *Request) {
	if req.ID == nil {
		return
	}
	result := PromptsListResult{
		Prompts: promptDefinitions(),
	}
	s.sendResponse(req.ID, result, nil)
}

// handlePromptsGet returns a prompt with its messages.
func (s *Server) handlePromptsGet(req *Request) {
	if req.ID == nil {
		return
	}
	var params PromptGetParams
	if err := json.Unmarshal(req.Params, &params); err != nil {
		s.sendResponse(req.ID, nil, &RPCError{
			Code:    -32602,
			Message: "invalid params: " + err.Error(),
		})
		return
	}

	result, rpcErr := s.getPrompt(params.Name, params.Arguments)
	if rpcErr != nil {
		s.sendResponse(req.ID, nil, rpcErr)
		return
	}
	s.sendResponse(req.ID, result, nil)
}

// parseAndAnalyzeColumns parses Kotlin code (via the workspace cache so
// repeated calls on identical content don't re-parse) and runs the
// per-file dispatcher.
func (s *Server) parseAndAnalyzeColumns(code string, path string) (scanner.FindingColumns, error) {
	file, err := s.workspace.ParseFile(context.Background(), path, []byte(code))
	if err != nil {
		return scanner.FindingColumns{}, err
	}
	return s.analyzerFor(bufferPaths(path)).AnalyzeFileColumns(file), nil
}

// bufferPaths returns the root lookup paths of a buffer, none when it has no path.
func bufferPaths(path string) []string {
	if path == "" {
		return nil
	}
	return []string{path}
}

// analyzerFor returns the analyzer for the marked project root of paths, found
// as a CLI scan of them finds it. A root's analyzer is built on first use and
// reused; paths under no marker get the shared unrooted analyzer.
func (s *Server) analyzerFor(paths []string) *pipeline.SingleFileAnalyzer {
	root, ok := projectroot.FindMarked(paths)
	if !ok {
		return s.analyzer
	}
	s.rootAnalyzersMu.Lock()
	defer s.rootAnalyzersMu.Unlock()
	if a, ok := s.rootAnalyzers[root]; ok {
		return a
	}
	if s.rootAnalyzers == nil {
		s.rootAnalyzers = make(map[string]*pipeline.SingleFileAnalyzer)
	}
	a := pipeline.NewSingleFileAnalyzer(s.analyzer.ActiveRules, nil)
	a.Dispatcher.SetProjectRoot(root)
	s.rootAnalyzers[root] = a
	return a
}

// parseKotlinCode parses Kotlin source code string into a scanner.File via
// the shared pipeline.ParseSingle helper.
func parseKotlinCode(code string, path string) (*scanner.File, error) {
	return pipeline.ParseSingle(context.Background(), path, []byte(code))
}
