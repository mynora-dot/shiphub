package mcp

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"shiphub/internal/docs"
)

const latest = "2025-11-25"

func supports(version string) bool {
	switch version {
	case latest, "2025-06-18", "2025-03-26", "2024-11-05":
		return true
	}
	return false
}

type request struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type response struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func failure(id json.RawMessage, code int, message string) *response {
	return &response{Version: "2.0", ID: id, Error: &rpcError{Code: code, Message: message}}
}

func (s *Server) execute(ctx context.Context, body []byte, defaultProject string) *response {
	var req request
	if !json.Valid(body) {
		return failure(nil, -32700, "Parse error")
	}
	if json.Unmarshal(body, &req) != nil || req.Version != "2.0" || req.Method == "" {
		return failure(nil, -32600, "Invalid Request")
	}
	if len(req.ID) == 0 {
		return nil
	}
	var val any
	idDecoder := json.NewDecoder(bytes.NewReader(req.ID))
	idDecoder.UseNumber()
	_ = idDecoder.Decode(&val)
	switch val.(type) {
	case string, json.Number:
	default:
		return failure(nil, -32600, "Invalid Request")
	}

	success := func(result any) *response {
		return &response{Version: "2.0", ID: req.ID, Result: result}
	}
	switch req.Method {
	case "initialize":
		var args struct {
			Version string `json:"protocolVersion"`
		}
		if json.Unmarshal(req.Params, &args) != nil || args.Version == "" {
			return failure(req.ID, -32602, "Invalid protocolVersion")
		}
		if !supports(args.Version) {
			args.Version = latest
		}
		return success(map[string]any{
			"protocolVersion": args.Version,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]any{"name": "shiphub-docs", "version": "1.0.0"},
		})
	case "ping":
		return success(map[string]any{})
	case "tools/list":
		return success(map[string]any{"tools": toolsForScope(defaultProject)})
	case "tools/call":
		var args struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if json.Unmarshal(req.Params, &args) != nil || args.Name == "" ||
			(len(args.Arguments) > 0 && !strings.HasPrefix(string(bytes.TrimSpace(args.Arguments)), "{")) {
			return failure(req.ID, -32602, "Invalid tool call")
		}
		result, err := call(ctx, s.Docs, defaultProject, args.Name, args.Arguments)
		isError := false
		if err != nil {
			switch {
			case errors.Is(err, errTool), errors.Is(err, errArguments), errors.Is(err, docs.ErrInvalid):
				return failure(req.ID, -32602, err.Error())
			case errors.Is(err, sql.ErrNoRows):
				isError, result = true, map[string]string{"error": "project or document not found"}
			default:
				return failure(req.ID, -32603, "Internal error")
			}
		}
		encoded, err := json.Marshal(result)
		if err != nil {
			return failure(req.ID, -32603, "Internal error")
		}
		return success(map[string]any{
			"content": []map[string]string{{"type": "text", "text": string(encoded)}},
			"isError": isError,
		})
	default:
		return failure(req.ID, -32601, "Method not found")
	}
}
