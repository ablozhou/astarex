package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/ablozhou/astarex/pkg/auth"
	"github.com/ablozhou/astarex/pkg/fabric"
	"github.com/ablozhou/astarex/pkg/rag"
	"github.com/ablozhou/astarex/pkg/uri"
)

// Server implements the Astarex MCP tool server (stdio and HTTP POST).
// It enforces per-call UCAN authorization so restricted agents only receive authorized logical file contents.
type Server struct {
	Retriever        rag.Retriever // Host-selected, never set from tool arguments.
	Client           fabric.Client
	URIConfig        uri.Config
	RootToken        string // Only used for stdio.
	TrustedIssuer    string
	ExpectedAudience string
}

func NewServer(client fabric.Client, uriCfg uri.Config, rootToken string) *Server {
	return &Server{
		Client:    client,
		URIConfig: uriCfg,
		RootToken: rootToken,
	}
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

type toolCallParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

// ServeStdio runs the MCP server over newline-delimited JSON-RPC on r/w.
func (s *Server) ServeStdio(ctx context.Context, r io.Reader, w io.Writer) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var req rpcRequest
		if err := json.Unmarshal(line, &req); err != nil {
			s.writeRPC(w, rpcResponse{
				JSONRPC: "2.0",
				Error:   &rpcError{Code: -32700, Message: "parse error"},
			})
			continue
		}
		resp := s.HandleRequest(ctx, req, s.RootToken)
		if len(req.ID) > 0 {
			s.writeRPC(w, resp)
		}
	}
	return scanner.Err()
}

// HTTPHandler returns an http.Handler for Streamable HTTP MCP requests.
func (s *Server) HTTPHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if r.URL.Path != "/mcp" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Origin") != "" {
			http.Error(w, "browser origins disabled", http.StatusForbidden)
			return
		}
		var token string
		if authHdr := r.Header.Get("Authorization"); strings.HasPrefix(authHdr, "Bearer ") {
			token = strings.TrimPrefix(authHdr, "Bearer ")
		}
		var req rpcRequest
		if err := json.NewDecoder(io.LimitReader(r.Body, 16<<20)).Decode(&req); err != nil {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(rpcResponse{
				JSONRPC: "2.0",
				Error:   &rpcError{Code: -32700, Message: "parse error"},
			})
			return
		}
		if req.Method == "tools/call" && token == "" {
			http.Error(w, "missing bearer token", http.StatusUnauthorized)
			return
		}
		resp := s.HandleRequest(r.Context(), req, token)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	})
}

func (s *Server) writeRPC(w io.Writer, resp rpcResponse) {
	b, _ := json.Marshal(resp)
	_, _ = w.Write(append(b, '\n'))
}

// HandleRequest processes a single JSON-RPC MCP request with token verification.
func (s *Server) HandleRequest(ctx context.Context, req rpcRequest, token string) rpcResponse {
	switch req.Method {
	case "initialize":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": "2024-11-05",
				"serverInfo": map[string]string{
					"name":    "astarex-mcp",
					"version": "1.0.0",
				},
				"capabilities": map[string]any{
					"tools": map[string]any{},
				},
			},
		}

	case "tools/list":
		defs := toolDefinitions()
		if _, ok := s.Client.(*fabric.FabricClient); ok {
			defs = append(defs, knowledgeTools()...)
		}
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"tools": defs,
			},
		}

	case "tools/call":
		var params toolCallParams
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: -32602, Message: "invalid params"}}
		}
		res, err := s.CallTool(ctx, params.Name, params.Arguments, token)
		if err != nil {
			return rpcResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Result: map[string]any{
					"isError": true,
					"content": []map[string]string{{"type": "text", "text": err.Error()}},
				},
			}
		}
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"content": []map[string]string{{"type": "text", "text": res}},
			},
		}

	default:
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32601, Message: fmt.Sprintf("method not found: %s", req.Method)},
		}
	}
}

// CallTool executes an MCP tool after verifying UCAN token authorization.
func (s *Server) CallTool(ctx context.Context, name string, rawArgs json.RawMessage, token string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var claims *auth.Claims
	if token != "" {
		var err error
		claims, err = auth.VerifyFor(token, time.Now(), s.TrustedIssuer, s.ExpectedAudience)
		if err != nil {
			return "", fmt.Errorf("unauthorized: %w", err)
		}
	} else {
		return "", errors.New("unauthorized: missing UCAN capability token")
	}

	switch name {
	case "knowledge_ingest", "knowledge_list", "knowledge_search", "knowledge_fetch", "knowledge_delete":
		return s.callKnowledge(ctx, name, rawArgs, claims)
	case "ax_read":
		var args struct {
			URI    string `json:"uri"`
			Offset int64  `json:"offset,omitempty"`
			Length int64  `json:"length,omitempty"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return "", err
		}
		canon, err := s.canonicalize(args.URI)
		if err != nil {
			return "", err
		}
		if err := auth.Authorize(claims, canon, auth.CapRead); err != nil {
			return "", err
		}
		const maxRead = 4 << 20
		if args.Offset < 0 || args.Length < 0 || args.Length > maxRead {
			return "", errors.New("invalid range or read exceeds 4 MiB")
		}
		rc, err := s.Client.Open(ctx, canon)
		if err != nil {
			return "", err
		}
		defer rc.Close()

		if args.Offset > 0 {
			if _, err := rc.Seek(args.Offset, io.SeekStart); err != nil {
				return "", err
			}
		}
		var reader io.Reader = rc
		if args.Length > 0 {
			reader = io.LimitReader(rc, args.Length)
		}
		b, err := io.ReadAll(io.LimitReader(reader, maxRead+1))
		if len(b) > maxRead {
			return "", errors.New("read exceeds 4 MiB, use offset and length")
		}
		if err != nil {
			return "", err
		}
		return string(b), nil

	case "ax_write":
		var args struct {
			URI     string `json:"uri"`
			Content string `json:"content"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return "", err
		}
		canon, err := s.canonicalize(args.URI)
		if err != nil {
			return "", err
		}
		if err := auth.Authorize(claims, canon, auth.CapWrite); err != nil {
			return "", err
		}
		dataBytes := []byte(args.Content)
		if err := s.Client.Put(ctx, canon, bytes.NewReader(dataBytes), int64(len(dataBytes))); err != nil {
			return "", err
		}
		return fmt.Sprintf("wrote %d bytes to %s", len(dataBytes), canon), nil

	case "ax_list":
		var args struct {
			URI string `json:"uri"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return "", err
		}
		canon, err := s.canonicalize(args.URI)
		if err != nil {
			return "", err
		}
		if err := auth.Authorize(claims, canon, auth.CapRead); err != nil {
			return "", err
		}
		items, err := s.Client.List(ctx, canon)
		if err != nil {
			return "", err
		}
		var allowed []fabric.StatInfo
		for _, it := range items {
			if auth.Authorize(claims, it.URI, auth.CapRead) == nil {
				allowed = append(allowed, it)
			}
		}
		b, _ := json.MarshalIndent(allowed, "", "  ")
		return string(b), nil

	case "ax_locate":
		var args struct {
			URI string `json:"uri"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return "", err
		}
		canon, err := s.canonicalize(args.URI)
		if err != nil {
			return "", err
		}
		if err := auth.Authorize(claims, canon, auth.CapRead); err != nil {
			return "", err
		}
		hint, err := s.Client.Locate(ctx, canon)
		if err != nil {
			return "", err
		}
		b, _ := json.MarshalIndent(hint, "", "  ")
		return string(b), nil

	case "ax_snapshot_rollback":
		var args struct {
			URIPrefix  string `json:"uri_prefix"`
			SnapshotID string `json:"snapshot_id"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return "", err
		}
		canon, err := s.canonicalize(args.URIPrefix)
		if err != nil {
			return "", err
		}
		if err := auth.Authorize(claims, canon, auth.CapAdmin); err != nil {
			return "", err
		}
		if err := s.Client.Rollback(ctx, canon, args.SnapshotID); err != nil {
			return "", err
		}
		return fmt.Sprintf("rolled back %s to snapshot %s", canon, args.SnapshotID), nil

	default:
		return "", fmt.Errorf("unknown tool: %s", name)
	}
}

func (s *Server) canonicalize(rawURI string) (string, error) {
	addr, err := uri.Parse(rawURI, s.URIConfig)
	if err != nil {
		return "", err
	}
	if addr.User == "" || addr.User != s.URIConfig.CurrentUser || addr.Domain != strings.ToLower(s.URIConfig.DefaultDomain) || addr.Port != 0 {
		return "", auth.ErrUnauthorized
	}
	return addr.String(), nil
}

func toolDefinitions() []map[string]any {
	return []map[string]any{
		{
			"name":        "ax_read",
			"description": "Read a logical file (with optional byte offset and length) from Astarex ax:// URI.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"uri":    map[string]string{"type": "string"},
					"offset": map[string]string{"type": "integer"},
					"length": map[string]string{"type": "integer"},
				},
				"required": []string{"uri"},
			},
		},
		{
			"name":        "ax_write",
			"description": "Write or update a file at an Astarex ax:// URI.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"uri":     map[string]string{"type": "string"},
					"content": map[string]string{"type": "string"},
				},
				"required": []string{"uri", "content"},
			},
		},
		{
			"name":        "ax_list",
			"description": "List entries under an Astarex ax:// directory URI.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"uri": map[string]string{"type": "string"},
				},
				"required": []string{"uri"},
			},
		},
		{
			"name":        "ax_locate",
			"description": "Return physical cloud/region LocationHint for data-local scheduling.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"uri": map[string]string{"type": "string"},
				},
				"required": []string{"uri"},
			},
		},
		{
			"name":        "ax_snapshot_rollback",
			"description": "Rollback a directory prefix (e.g. agents/) to a prior snapshot commit ID.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"uri_prefix":  map[string]string{"type": "string"},
					"snapshot_id": map[string]string{"type": "string"},
				},
				"required": []string{"uri_prefix", "snapshot_id"},
			},
		},
	}
}
