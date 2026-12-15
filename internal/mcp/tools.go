package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"shiphub/internal/docs"
)

type tool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Schema      map[string]any `json:"inputSchema"`
}

func schema(properties map[string]any, required ...string) map[string]any {
	object := map[string]any{"type": "object", "properties": properties, "additionalProperties": false}
	if len(required) != 0 {
		object["required"] = required
	}
	return object
}

var str = map[string]string{"type": "string"}

func toolsForScope(defaultProject string) []tool {
	scopeNote := ""
	projectRequired := []string{"project_id"}
	readRequired := []string{"project_id", "path"}
	if defaultProject != "" {
		scopeNote = " [Default project: " + defaultProject + "]"
		projectRequired = nil
		readRequired = []string{"path"}
	}
	return []tool{
		{"list_projects", "List indexed ShipHub projects and document counts", schema(map[string]any{})},
		{"resolve_project", "Resolve a ShipHub project_id and document tree from a Git remote URL, owner/repo slug, or workspace folder/name hint" + scopeNote,
			schema(map[string]any{"repo": str, "hint": str})},
		{"get_project_overview", "Read a project's document tree and application summary" + scopeNote,
			schema(map[string]any{"project_id": str}, projectRequired...)},
		{"search_docs", "Find matching text in indexed Markdown files" + scopeNote,
			schema(map[string]any{"query": str, "project_id": str, "path_prefix": str,
				"limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 20, "default": 8}}, "query")},
		{"read_doc", "Read a Markdown file by inclusive, one-based line range" + scopeNote,
			schema(map[string]any{"project_id": str, "path": str,
				"start_line": map[string]any{"type": "integer", "minimum": 1},
				"end_line":   map[string]any{"type": "integer", "minimum": 1}}, readRequired...)},
	}
}

var errArguments = errors.New("invalid tool arguments")
var errTool = errors.New("unknown tool")

func call(ctx context.Context, service *docs.Service, defaultProject, name string, args json.RawMessage) (any, error) {
	switch name {
	case "list_projects":
		var in map[string]any
		if len(args) != 0 && (json.Unmarshal(args, &in) != nil || len(in) != 0) {
			return nil, errArguments
		}
		return service.Projects(ctx, false)
	case "resolve_project":
		var in struct {
			Repo string `json:"repo"`
			Hint string `json:"hint"`
		}
		if len(args) != 0 && json.Unmarshal(args, &in) != nil {
			return nil, errArguments
		}
		if strings.TrimSpace(in.Repo) == "" && strings.TrimSpace(in.Hint) == "" {
			if defaultProject != "" {
				return service.Overview(ctx, defaultProject)
			}
			return nil, errArguments
		}
		return service.Resolve(ctx, in.Repo, in.Hint)
	case "get_project_overview":
		var in struct {
			Project string `json:"project_id"`
		}
		if len(args) != 0 && json.Unmarshal(args, &in) != nil {
			return nil, errArguments
		}
		if in.Project == "" {
			in.Project = defaultProject
		}
		if in.Project == "" {
			return nil, errArguments
		}
		return service.Overview(ctx, in.Project)
	case "search_docs":
		in := struct {
			Query   string `json:"query"`
			Project string `json:"project_id"`
			Prefix  string `json:"path_prefix"`
			Limit   int    `json:"limit"`
		}{Limit: 8}
		if json.Unmarshal(args, &in) != nil || in.Limit < 1 || in.Limit > 20 {
			return nil, errArguments
		}
		if in.Project == "" {
			in.Project = defaultProject
		}
		return service.Search(ctx, in.Query, in.Project, in.Prefix, in.Limit)
	case "read_doc":
		var in struct {
			Project string `json:"project_id"`
			Path    string `json:"path"`
			Start   *int   `json:"start_line"`
			End     *int   `json:"end_line"`
		}
		if json.Unmarshal(args, &in) != nil || in.Path == "" {
			return nil, errArguments
		}
		if in.Project == "" {
			in.Project = defaultProject
		}
		if in.Project == "" {
			return nil, errArguments
		}
		start, end := 1, 0
		if in.Start != nil {
			start = *in.Start
		}
		if in.End != nil {
			end = *in.End
		}
		if start < 1 || in.End != nil && end < start {
			return nil, errArguments
		}
		doc, err := service.Read(ctx, in.Project, in.Path, start, end, true)
		if err != nil {
			return nil, err
		}
		// Keep the Markdown content once in the tool result.
		return map[string]any{
			"project_id": doc.Project, "path": doc.Path, "title": doc.Title, "content": doc.Content,
			"start_line": doc.Start, "end_line": doc.End, "total_lines": doc.Total, "has_more": doc.HasMore,
			"commit_sha": doc.Commit, "truncated_line": doc.TruncatedLine,
		}, nil
	default:
		return nil, errTool
	}
}
