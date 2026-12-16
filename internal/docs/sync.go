package docs

import (
	"bytes"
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
	"shiphub/internal/scheduler"
	"shiphub/internal/storage"
)

func docContentType(filePath string) string {
	switch strings.ToLower(path.Ext(filePath)) {
	case ".html", ".htm":
		return "text/html; charset=utf-8"
	default:
		return "text/markdown; charset=utf-8"
	}
}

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

type existingDoc struct {
	blobSHA         string
	storageProvider string
	objectKey       string
}

func (s *Service) Sync(ctx context.Context, id string, source config.Repository) (string, error) {
	cfg := s.Config()
	targetProvider := s.resolveStorage(cfg, source)
	var remote storage.StorageProvider
	if targetProvider != "local" && s.Storage != nil {
		var err error
		remote, err = s.Storage.Get(cfg, targetProvider)
		if err != nil {
			return "", fmt.Errorf("doc storage provider %q: %w", targetProvider, err)
		}
	} else {
		targetProvider = "local"
	}

	tree, err := s.GitHub.Tree(ctx, source.Repo, source.Branch)
	if err != nil {
		return "", err
	}
	rows, err := s.DB.Read.QueryContext(ctx, `SELECT path,blob_sha,storage_provider,object_key FROM docs_files WHERE project_id=? AND repo=? COLLATE NOCASE`, id, source.Repo)
	if err != nil {
		return "", err
	}
	existing := make(map[string]existingDoc)
	for rows.Next() {
		var filePath string
		var rec existingDoc
		if err := rows.Scan(&filePath, &rec.blobSHA, &rec.storageProvider, &rec.objectKey); err != nil {
			rows.Close()
			return "", err
		}
		existing[filePath] = rec
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return "", err
	}
	rows.Close()

	type docEntry struct {
		path string
		sha  string
	}
	var matched []docEntry
	for _, entry := range tree.Entries {
		if entry.Type != "blob" || entry.Mode == "120000" || entry.SHA == "" || !Matches(entry.Path, source.DocPaths) {
			continue
		}
		matched = append(matched, docEntry{path: entry.Path, sha: entry.SHA})
	}

	active := make(map[string]bool, len(matched))
	updated := 0
	for idx, entry := range matched {
		active[entry.path] = true
		objectKey := ""
		if targetProvider != "local" {
			objectKey = path.Join("docs", id, entry.path)
		}
		prev := existing[entry.path]
		if prev.blobSHA == entry.sha && prev.storageProvider == targetProvider && prev.objectKey == objectKey {
			continue
		}
		scheduler.ReportProgress(ctx, scheduler.Progress{
			Stage:       "同步文档",
			CurrentItem: entry.path,
			DoneItems:   idx,
			TotalItems:  len(matched),
		})
		content, err := s.GitHub.ReadBlob(ctx, source.Repo, entry.sha, MaxDocument)
		if err != nil {
			return "", fmt.Errorf("read document %q: %w", entry.path, err)
		}
		if !utf8.Valid(content) {
			return "", fmt.Errorf("document %q is not UTF-8", entry.path)
		}
		p, ok := s.project(id)
		if !ok || !strings.EqualFold(p.Repo, source.Repo) {
			return "", fmt.Errorf("document project source changed")
		}
		if remote != nil {
			scheduler.ReportProgress(ctx, scheduler.Progress{
				Stage:       "上传文档至 " + targetProvider,
				CurrentItem: entry.path,
				DoneItems:   idx,
				TotalItems:  len(matched),
				BytesDone:   0,
				BytesTotal:  int64(len(content)),
			})
			if err := remote.PutObject(ctx, objectKey, bytes.NewReader(content), int64(len(content)), docContentType(entry.path)); err != nil {
				return "", fmt.Errorf("upload document %q to %s: %w", entry.path, targetProvider, err)
			}
			// Clean up previous remote object if provider or key changed.
			if prev.storageProvider != "" && prev.storageProvider != "local" && prev.objectKey != "" &&
				(prev.storageProvider != targetProvider || prev.objectKey != objectKey) && s.Storage != nil {
				if oldProv, err := s.Storage.Get(cfg, prev.storageProvider); err == nil {
					_ = oldProv.DeleteObject(ctx, prev.objectKey)
				}
			}
		}
		at := tree.Date.UTC()
		if at.IsZero() {
			at = time.Now().UTC()
		}
		meta := parseMetadata(entry.path, string(content))
		metadata, _ := json.Marshal(meta)
		hash := fmt.Sprintf("%x", sha256.Sum256(content))
		if _, err := s.DB.Write.ExecContext(ctx, `INSERT INTO docs_files(project_id,repo,path,title,content,content_hash,commit_sha,
			line_count,size_bytes,updated_at,blob_sha,metadata_json,storage_provider,object_key) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)
			ON CONFLICT(project_id,path) DO UPDATE SET repo=excluded.repo,title=excluded.title,content=excluded.content,
			content_hash=excluded.content_hash,commit_sha=excluded.commit_sha,line_count=excluded.line_count,
			size_bytes=excluded.size_bytes,updated_at=excluded.updated_at,blob_sha=excluded.blob_sha,metadata_json=excluded.metadata_json,
			storage_provider=excluded.storage_provider,object_key=excluded.object_key`,
			id, source.Repo, entry.path, meta.Title, string(content), hash, tree.Commit,
			len(lines(string(content))), len(content), at, entry.sha, string(metadata), targetProvider, objectKey); err != nil {
			return "", err
		}
		updated++
		scheduler.ReportProgress(ctx, scheduler.Progress{
			Stage:       "同步文档",
			CurrentItem: entry.path,
			DoneItems:   idx + 1,
			TotalItems:  len(matched),
		})
	}
	p, ok := s.project(id)
	if !ok || !strings.EqualFold(p.Repo, source.Repo) {
		return "", fmt.Errorf("document project source changed")
	}
	if err := s.prune(ctx, cfg, id, source.Repo, existing, active); err != nil {
		return "", err
	}
	if targetProvider != "local" {
		return fmt.Sprintf("%d documents indexed (%s), %d changed", len(active), targetProvider, updated), nil
	}
	return fmt.Sprintf("%d documents indexed, %d changed", len(active), updated), nil
}

func (s *Service) prune(ctx context.Context, cfg *config.Config, id, repo string, existing map[string]existingDoc, keep map[string]bool) error {
	tx, err := s.DB.Write.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM docs_files WHERE project_id=? AND repo<>? COLLATE NOCASE`, id, repo); err != nil {
		return err
	}
	var toDelete []existingDoc
	for file, rec := range existing {
		if !keep[file] {
			if _, err := tx.ExecContext(ctx, `DELETE FROM docs_files WHERE project_id=? AND path=? AND repo=? COLLATE NOCASE`, id, file, repo); err != nil {
				return err
			}
			if rec.storageProvider != "" && rec.storageProvider != "local" && rec.objectKey != "" {
				toDelete = append(toDelete, rec)
			}
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO doc_project_sync(project_id,repo) VALUES (?,?)
		ON CONFLICT(project_id) DO UPDATE SET repo=excluded.repo,synced_at=CURRENT_TIMESTAMP`, id, repo); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if s.Storage != nil {
		for _, rec := range toDelete {
			if prov, err := s.Storage.Get(cfg, rec.storageProvider); err == nil {
				_ = prov.DeleteObject(ctx, rec.objectKey)
			}
		}
	}
	return nil
}

func lines(content string) []string {
	if content == "" {
		return []string{}
	}
	return strings.Split(strings.TrimSuffix(strings.ReplaceAll(content, "\r\n", "\n"), "\n"), "\n")
}
