package docs

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
	"shiphub/internal/config"
)

var htmlTitleRe = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)

func Matches(file string, allowed []string) bool {
	ext := strings.ToLower(path.Ext(file))
	if !config.Path(file) || (ext != ".md" && ext != ".mdx" && ext != ".html" && ext != ".htm") {
		return false
	}
	for _, p := range allowed {
		if file == p || (strings.HasSuffix(p, "/") || strings.HasSuffix(p, "/**")) && strings.HasPrefix(file, strings.TrimSuffix(p, "**")) {
			return true
		}
	}
	return false
}

type Metadata struct {
	Title   string   `yaml:"title" json:"title"`
	Tags    []string `yaml:"tags" json:"tags"`
	Version string   `yaml:"version" json:"version"`
}

func parseMetadata(name, content string) Metadata {
	meta := Metadata{}
	ext := strings.ToLower(path.Ext(name))
	if ext == ".html" || ext == ".htm" {
		if m := htmlTitleRe.FindStringSubmatch(content); len(m) == 2 {
			meta.Title = strings.TrimSpace(m[1])
		}
		if meta.Title == "" {
			meta.Title = path.Base(name)
		}
		return meta
	}
	text := strings.ReplaceAll(strings.TrimPrefix(content, "\ufeff"), "\r\n", "\n")
	if strings.HasPrefix(text, "---\n") {
		if at := strings.Index(text[4:], "\n---"); at >= 0 {
			_ = yaml.Unmarshal([]byte(text[4:4+at]), &meta)
			text = text[4+at+4:]
		}
	}
	if strings.TrimSpace(meta.Title) != "" {
		return meta
	}
	fenced := false
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			fenced = !fenced
		}
		if !fenced && strings.HasPrefix(line, "# ") {
			meta.Title = strings.TrimSpace(strings.TrimRight(line[2:], "#"))
			break
		}
	}
	if meta.Title == "" {
		meta.Title = path.Base(name)
	}
	return meta
}

func (s *Service) Sync(ctx context.Context, id string, source config.Repository) (string, error) {
	tree, err := s.GitHub.Tree(ctx, source.Repo, source.Branch)
	if err != nil {
		return "", err
	}
	rows, err := s.DB.Read.QueryContext(ctx, `SELECT path,blob_sha FROM docs_files WHERE project_id=? AND repo=? COLLATE NOCASE`, id, source.Repo)
	if err != nil {
		return "", err
	}
	existing := make(map[string]string)
	for rows.Next() {
		var path, sha string
		if err := rows.Scan(&path, &sha); err != nil {
			rows.Close()
			return "", err
		}
		existing[path] = sha
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return "", err
	}
	rows.Close()
	active := make(map[string]bool)
	updated := 0
	for _, entry := range tree.Entries {
		if entry.Type != "blob" || entry.Mode == "120000" || entry.SHA == "" || !Matches(entry.Path, source.DocPaths) {
			continue
		}
		active[entry.Path] = true
		if existing[entry.Path] == entry.SHA {
			continue
		}
		content, err := s.GitHub.ReadBlob(ctx, source.Repo, entry.SHA, MaxDocument)
		if err != nil {
			return "", fmt.Errorf("read document %q: %w", entry.Path, err)
		}
		if !utf8.Valid(content) {
			return "", fmt.Errorf("document %q is not UTF-8", entry.Path)
		}
		p, ok := s.project(id)
		if !ok || !strings.EqualFold(p.Repo, source.Repo) {
			return "", fmt.Errorf("document project source changed")
		}
		at := tree.Date.UTC()
		if at.IsZero() {
			at = time.Now().UTC()
		}
		meta := parseMetadata(entry.Path, string(content))
		metadata, _ := json.Marshal(meta)
		hash := fmt.Sprintf("%x", sha256.Sum256(content))
		if _, err := s.DB.Write.ExecContext(ctx, `INSERT INTO docs_files(project_id,repo,path,title,content,content_hash,commit_sha,
			line_count,size_bytes,updated_at,blob_sha,metadata_json) VALUES (?,?,?,?,?,?,?,?,?,?,?,?)
			ON CONFLICT(project_id,path) DO UPDATE SET repo=excluded.repo,title=excluded.title,content=excluded.content,
			content_hash=excluded.content_hash,commit_sha=excluded.commit_sha,line_count=excluded.line_count,
			size_bytes=excluded.size_bytes,updated_at=excluded.updated_at,blob_sha=excluded.blob_sha,metadata_json=excluded.metadata_json`,
			id, source.Repo, entry.Path, meta.Title, string(content), hash, tree.Commit,
			len(lines(string(content))), len(content), at, entry.SHA, string(metadata)); err != nil {
			return "", err
		}
		updated++
	}
	p, ok := s.project(id)
	if !ok || !strings.EqualFold(p.Repo, source.Repo) {
		return "", fmt.Errorf("document project source changed")
	}
	if err := s.prune(ctx, id, source.Repo, existing, active); err != nil {
		return "", err
	}
	return fmt.Sprintf("%d documents indexed, %d changed", len(active), updated), nil
}

func (s *Service) prune(ctx context.Context, id, repo string, existing map[string]string, keep map[string]bool) error {
	tx, err := s.DB.Write.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM docs_files WHERE project_id=? AND repo<>? COLLATE NOCASE`, id, repo); err != nil {
		return err
	}
	for file := range existing {
		if !keep[file] {
			if _, err := tx.ExecContext(ctx, `DELETE FROM docs_files WHERE project_id=? AND path=? AND repo=? COLLATE NOCASE`, id, file, repo); err != nil {
				return err
			}
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO doc_project_sync(project_id,repo) VALUES (?,?)
		ON CONFLICT(project_id) DO UPDATE SET repo=excluded.repo,synced_at=CURRENT_TIMESTAMP`, id, repo); err != nil {
		return err
	}
	return tx.Commit()
}

func lines(content string) []string {
	if content == "" {
		return []string{}
	}
	return strings.Split(strings.TrimSuffix(strings.ReplaceAll(content, "\r\n", "\n"), "\n"), "\n")
}
