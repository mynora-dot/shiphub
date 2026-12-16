package github

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// ErrConflict indicates that the target path already exists in the repository.
var ErrConflict = errors.New("target path already exists")

type CommitFile struct {
	Path    string
	Content []byte
}

type CommitResult struct {
	Repo      string   `json:"repo"`
	Branch    string   `json:"branch"`
	CommitSHA string   `json:"commit_sha"`
	HTMLURL   string   `json:"html_url"`
	Paths     []string `json:"paths"`
}

func (g *Client) doJSON(ctx context.Context, method, endpoint string, payload any, out any) error {
	var bodyReader *bytes.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		bodyReader = bytes.NewReader(raw)
	} else {
		bodyReader = bytes.NewReader(nil)
	}
	address := strings.TrimSuffix(g.base.String(), "/") + endpoint
	req, err := http.NewRequestWithContext(ctx, method, address, bodyReader)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "ShipHub")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if tok := g.tokenFor(ctx); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := g.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return apiError(resp)
	}
	if out == nil {
		return nil
	}
	body, err := readBounded(resp.Body, maxMetadata)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(body, out); err != nil {
		return errors.New("invalid GitHub API JSON")
	}
	return nil
}

func (g *Client) invalidateRepoCache(repo string) {
	needle := "/repos/" + repo
	g.mu.Lock()
	for k, v := range g.cache {
		if strings.Contains(k, needle) {
			g.bytes -= len(v.body)
			delete(g.cache, k)
		}
	}
	if g.bytes < 0 {
		g.bytes = 0
	}
	g.mu.Unlock()
}

func encodePathSegments(p string) string {
	parts := strings.Split(strings.TrimPrefix(p, "/"), "/")
	for i, seg := range parts {
		parts[i] = url.PathEscape(seg)
	}
	return strings.Join(parts, "/")
}

// CommitFiles writes multiple files to repo@branch in a single atomic Git commit
// via the GitHub Git Data API. If checkDir is non-empty and already exists on the
// target branch, ErrConflict is returned without creating any commit.
func (g *Client) CommitFiles(ctx context.Context, repo, branch, checkDir, message string, files []CommitFile) (CommitResult, error) {
	if len(files) == 0 {
		return CommitResult{}, errors.New("no files to commit")
	}
	branch = strings.TrimSpace(branch)
	if branch == "" {
		var repoInfo struct {
			DefaultBranch string `json:"default_branch"`
		}
		if err := g.doJSON(ctx, http.MethodGet, "/repos/"+repo, nil, &repoInfo); err != nil {
			return CommitResult{}, err
		}
		branch = strings.TrimSpace(repoInfo.DefaultBranch)
		if branch == "" {
			branch = "main"
		}
	}

	if checkDir != "" {
		checkEndpoint := fmt.Sprintf("/repos/%s/contents/%s?ref=%s", repo, encodePathSegments(checkDir), url.QueryEscape(branch))
		err := g.doJSON(ctx, http.MethodGet, checkEndpoint, nil, nil)
		if err == nil {
			return CommitResult{}, ErrConflict
		}
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.Status != http.StatusNotFound {
			return CommitResult{}, err
		}
	}

	// 1. Resolve current branch HEAD commit SHA.
	var ref struct {
		Object struct {
			SHA string `json:"sha"`
		} `json:"object"`
	}
	if err := g.doJSON(ctx, http.MethodGet, "/repos/"+repo+"/git/ref/heads/"+encodePathSegments(branch), nil, &ref); err != nil {
		return CommitResult{}, err
	}
	if ref.Object.SHA == "" {
		return CommitResult{}, errors.New("target branch ref has empty commit SHA")
	}

	// 2. Resolve base tree SHA from HEAD commit.
	var headCommit struct {
		Tree struct {
			SHA string `json:"sha"`
		} `json:"tree"`
	}
	if err := g.doJSON(ctx, http.MethodGet, "/repos/"+repo+"/git/commits/"+ref.Object.SHA, nil, &headCommit); err != nil {
		return CommitResult{}, err
	}
	if headCommit.Tree.SHA == "" {
		return CommitResult{}, errors.New("head commit has empty tree SHA")
	}

	// 3. Create Git blobs for each file.
	type treeEntry struct {
		Path string `json:"path"`
		Mode string `json:"mode"`
		Type string `json:"type"`
		SHA  string `json:"sha"`
	}
	treeEntries := make([]treeEntry, 0, len(files))
	paths := make([]string, 0, len(files))
	for _, f := range files {
		var blob struct {
			SHA string `json:"sha"`
		}
		err := g.doJSON(ctx, http.MethodPost, "/repos/"+repo+"/git/blobs", map[string]string{
			"content":  base64.StdEncoding.EncodeToString(f.Content),
			"encoding": "base64",
		}, &blob)
		if err != nil {
			return CommitResult{}, err
		}
		treeEntries = append(treeEntries, treeEntry{
			Path: f.Path,
			Mode: "100644",
			Type: "blob",
			SHA:  blob.SHA,
		})
		paths = append(paths, f.Path)
	}

	// 4. Create new tree on top of base tree.
	var newTree struct {
		SHA string `json:"sha"`
	}
	if err := g.doJSON(ctx, http.MethodPost, "/repos/"+repo+"/git/trees", map[string]any{
		"base_tree": headCommit.Tree.SHA,
		"tree":      treeEntries,
	}, &newTree); err != nil {
		return CommitResult{}, err
	}

	// 5. Create commit object.
	var newCommit struct {
		SHA     string `json:"sha"`
		HTMLURL string `json:"html_url"`
	}
	if err := g.doJSON(ctx, http.MethodPost, "/repos/"+repo+"/git/commits", map[string]any{
		"message": message,
		"tree":    newTree.SHA,
		"parents": []string{ref.Object.SHA},
	}, &newCommit); err != nil {
		return CommitResult{}, err
	}

	// 6. Fast-forward branch ref to new commit.
	if err := g.doJSON(ctx, http.MethodPatch, "/repos/"+repo+"/git/refs/heads/"+encodePathSegments(branch), map[string]any{
		"sha":   newCommit.SHA,
		"force": false,
	}, nil); err != nil {
		return CommitResult{}, err
	}

	g.invalidateRepoCache(repo)

	htmlURL := newCommit.HTMLURL
	if htmlURL == "" {
		htmlURL = fmt.Sprintf("https://github.com/%s/commit/%s", repo, newCommit.SHA)
	}
	return CommitResult{
		Repo:      repo,
		Branch:    branch,
		CommitSHA: newCommit.SHA,
		HTMLURL:   htmlURL,
		Paths:     paths,
	}, nil
}
