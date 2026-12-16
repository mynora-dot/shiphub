package docs

import (
	"context"
	"database/sql"
	"encoding/json"
	"html"
	"io"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"shiphub/internal/config"
	"shiphub/internal/storage"
)

type Hit struct {
	Project string  `json:"project_id"`
	Path    string  `json:"path"`
	Title   string  `json:"title"`
	Snippet string  `json:"snippet"`
	Score   float64 `json:"score"`
}

func (s *Service) Search(ctx context.Context, query, project, prefix string, limit int) ([]Hit, error) {
	query = strings.TrimSpace(query)
	if query == "" || len(query) > 512 || strings.ContainsRune(query, 0) || limit < 1 || limit > 100 ||
		prefix != "" && !config.Path(strings.TrimSuffix(prefix, "/")) {
		return nil, ErrInvalid
	}
	var conditions []string
	var args []any
	for _, p := range s.sources() {
		if project == "" || p.ID == project {
			conditions = append(conditions, "(d.project_id=? AND d.repo=? COLLATE NOCASE)")
			args = append(args, p.ID, p.Repo)
		}
	}
	result := []Hit{}
	if len(conditions) == 0 {
		return result, nil
	}
	where := " AND (" + strings.Join(conditions, " OR ") + ") AND substr(d.path,1,length(?))=?"
	args = append(args, prefix, prefix, limit)
	var statement string
	if utf8.RuneCountInString(query) >= 3 {
		statement = `SELECT d.project_id,d.path,d.title,snippet(docs_fts,-1,char(1),char(2),'…',18),-bm25(docs_fts)
			FROM docs_fts JOIN docs_files d ON d.id=docs_fts.rowid WHERE docs_fts MATCH ?` + where +
			` ORDER BY bm25(docs_fts),d.project_id,d.path LIMIT ?`
		args = append([]any{`"` + strings.ReplaceAll(query, `"`, `""`) + `"`}, args...)
	} else {
		statement = `SELECT d.project_id,d.path,d.title,
			CASE WHEN instr(lower(d.content),lower(?))>0 THEN
			  substr(d.content,max(instr(lower(d.content),lower(?))-24,1),min(25,instr(lower(d.content),lower(?)))) ||
			  char(1) || substr(d.content,instr(lower(d.content),lower(?)),length(?)) || char(2) ||
			  substr(d.content,instr(lower(d.content),lower(?))+length(?),52)
			ELSE substr(d.title||' '||d.path,1,100) END,0
			FROM docs_files d WHERE (instr(lower(d.content),lower(?))>0 OR instr(lower(d.title),lower(?))>0
				OR instr(lower(d.path),lower(?))>0)` + where + ` ORDER BY d.project_id,d.path LIMIT ?`
		args = append([]any{query, query, query, query, query, query, query, query, query, query}, args...)
	}
	rows, err := s.DB.Read.QueryContext(ctx, statement, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var item Hit
		if err := rows.Scan(&item.Project, &item.Path, &item.Title, &item.Snippet, &item.Score); err != nil {
			return nil, err
		}
		item.Snippet = strings.NewReplacer("\x01", "<mark>", "\x02", "</mark>").Replace(html.EscapeString(item.Snippet))
		result = append(result, item)
	}
	return result, rows.Err()
}

type Document struct {
	Project string `json:"project_id"`
	File
	Repo          string   `json:"repo"`
	Commit        string   `json:"commit_sha"`
	OSSURL        string   `json:"oss_url,omitempty"`
	Metadata      Metadata `json:"metadata"`
	Content       string   `json:"content"`
	Lines         []string `json:"lines"`
	Total         int      `json:"total_lines"`
	Start         int      `json:"start_line"`
	End           int      `json:"end_line"`
	HasMore       bool     `json:"has_more"`
	TruncatedLine bool     `json:"truncated_line,omitempty"`
}

func (s *Service) Read(ctx context.Context, id, docPath string, start, end int, limited bool) (Document, error) {
	p, ok := s.project(id)
	if !ok {
		return Document{}, sql.ErrNoRows
	}
	if !config.Path(docPath) || start < 0 || end < 0 || (end != 0 && end < start) {
		return Document{}, ErrInvalid
	}
	out := Document{Project: id, Repo: p.Repo}
	var raw, meta string
	var updated time.Time
	err := s.DB.Read.QueryRowContext(ctx, `SELECT path,title,content,commit_sha,metadata_json,storage_provider,object_key,updated_at FROM docs_files
		WHERE project_id=? AND repo=? COLLATE NOCASE AND path=?`, id, p.Repo, docPath).
		Scan(&out.Path, &out.Title, &raw, &out.Commit, &meta, &out.StorageProvider, &out.ObjectKey, &updated)
	if err != nil {
		return Document{}, err
	}
	if out.StorageProvider != "" && out.StorageProvider != "local" && out.ObjectKey != "" && s.Storage != nil {
		cfg := s.Config()
		if prov, pErr := s.Storage.Get(cfg, out.StorageProvider); pErr == nil {
			if raw == "" {
				if rr, ok := prov.(storage.RemoteReader); ok {
					if rc, oErr := rr.OpenObject(ctx, out.ObjectKey); oErr == nil {
						if body, rErr := io.ReadAll(io.LimitReader(rc, MaxDocument)); rErr == nil {
							raw = string(body)
						}
						rc.Close()
					}
				}
			}
			var maxTTL time.Duration
			if cfg.StoragePolicy.MaxSignTTLSeconds > 0 {
				maxTTL = time.Duration(cfg.StoragePolicy.MaxSignTTLSeconds) * time.Second
			}
			if signedURL, uErr := prov.PresignGetURL(ctx, out.ObjectKey, path.Base(out.Path), maxTTL); uErr == nil {
				out.OSSURL = signedURL
			}
		}
	}
	if err := json.Unmarshal([]byte(meta), &out.Metadata); err != nil {
		return Document{}, err
	}
	all := lines(raw)
	out.Total, out.LineCount, out.UpdatedAt = len(all), len(all), updated
	if start == 0 {
		start = 1
	}
	if start > len(all)+1 {
		return Document{}, ErrInvalid
	}
	if end == 0 {
		end = len(all)
		if limited {
			end = min(end, start+299)
		}
	}
	if limited {
		end = min(end, start+499)
	}
	out.Start, out.End = start, min(end, len(all))
	out.Lines = make([]string, 0, max(0, out.End-start+1))
	var used int
	for i := start - 1; i < out.End; i++ {
		line := all[i]
		if limited && used+len(line) > 32<<10 {
			if len(out.Lines) == 0 {
				cap := 32 << 10
				for cap > 0 && !utf8.RuneStart(line[cap]) {
					cap--
				}
				out.Lines = append(out.Lines, line[:cap])
				out.TruncatedLine = true
			}
			break
		}
		used += len(line) + 1
		out.Lines = append(out.Lines, line)
	}
	out.End = out.Start - 1 + len(out.Lines)
	out.HasMore = out.End < out.Total
	out.Content = strings.Join(out.Lines, "\n")
	if !limited && start == 1 && out.End == out.Total {
		out.Content = raw
	}
	return out, nil
}
