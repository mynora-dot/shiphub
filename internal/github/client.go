package github

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const apiHost = "https://api.github.com"
const maxMetadata = 12 << 20

type Client struct {
	base  *url.URL
	token string
	http  *http.Client
	mu    sync.Mutex
	cache map[string]cachedResponse
	bytes int
}

type cachedResponse struct {
	etag string
	body []byte
}

type APIError struct {
	Status int
	Code   string
}

func (e *APIError) Error() string { return fmt.Sprintf("%s (HTTP %d)", e.Code, e.Status) }

func New(base, token string) (*Client, error) {
	if base == "" {
		base = apiHost
	}
	u, err := url.Parse(base)
	if err != nil || u.User != nil || u.Host == "" || u.RawQuery != "" || u.Fragment != "" ||
		(u.Scheme != "https" && u.Scheme != "http") {
		return nil, errors.New("invalid GitHub API base")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = 20 * time.Second
	transport.MaxIdleConnsPerHost = 8
	h := &http.Client{Transport: transport}
	h.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 || req.URL.User != nil {
			return errors.New("invalid GitHub redirect")
		}
		if req.URL.Host != u.Host || req.URL.Scheme != u.Scheme {
			req.Header.Del("Authorization")
			if req.URL.Scheme != "https" && !(u.Scheme == "http" && loopback(req.URL.Hostname())) {
				return errors.New("insecure GitHub redirect")
			}
		}
		// Validate the request context in our caller, even across signed CDN redirects.
		return nil
	}
	return &Client{base: u, token: token, http: h, cache: make(map[string]cachedResponse)}, nil
}

func loopback(host string) bool {
	ip := net.ParseIP(host)
	return host == "localhost" || ip != nil && ip.IsLoopback()
}

func apiError(resp *http.Response) error {
	code := "GITHUB_API_FAILED"
	switch {
	case resp.StatusCode == 429 || resp.Header.Get("X-RateLimit-Remaining") == "0" || resp.Header.Get("Retry-After") != "":
		code = "GITHUB_RATE_LIMIT"
	case resp.StatusCode == 401 || resp.StatusCode == 403:
		code = "GITHUB_AUTH_FAILED"
	case resp.StatusCode == 404:
		code = "GITHUB_NOT_FOUND"
	}
	return &APIError{Status: resp.StatusCode, Code: code}
}

type tokenCtxKey struct{}

// WithToken overrides the GitHub bearer token for requests made with ctx.
func WithToken(ctx context.Context, token string) context.Context {
	if token == "" {
		return ctx
	}
	return context.WithValue(ctx, tokenCtxKey{}, token)
}

func (g *Client) tokenFor(ctx context.Context) string {
	if ctx != nil {
		if tok, ok := ctx.Value(tokenCtxKey{}).(string); ok && tok != "" {
			return tok
		}
	}
	return g.token
}

func (g *Client) cacheKey(ctx context.Context, endpoint string) string {
	tok := g.tokenFor(ctx)
	if tok == "" {
		return "anon:" + endpoint
	}
	sum := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(sum[:8]) + ":" + endpoint
}

func (g *Client) VerifyToken(ctx context.Context, token, repo string) (string, error) {
	reqCtx := WithToken(ctx, token)
	repo = strings.TrimSpace(repo)
	if repo != "" {
		resp, err := g.get(reqCtx, "/repos/"+repo, "application/vnd.github+json", "")
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		body, err := readBounded(resp.Body, 256<<10)
		if err != nil {
			return "", err
		}
		var info Repository
		if err := json.Unmarshal(body, &info); err != nil {
			return "", errors.New("invalid GitHub API JSON")
		}
		return info.FullName, nil
	}
	var user struct {
		Login string `json:"login"`
	}
	resp, err := g.get(reqCtx, "/user", "application/vnd.github+json", "")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, err := readBounded(resp.Body, 256<<10)
	if err != nil {
		return "", err
	}
	if err := json.Unmarshal(body, &user); err != nil {
		return "", errors.New("invalid GitHub API JSON")
	}
	return user.Login, nil
}

func (g *Client) get(ctx context.Context, endpoint, accept, etag string) (*http.Response, error) {
	address := strings.TrimSuffix(g.base.String(), "/") + endpoint
	tok := g.tokenFor(ctx)
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
		if err != nil {
			return nil, errors.New("invalid GitHub API request")
		}
		req.Header.Set("Accept", accept)
		req.Header.Set("User-Agent", "ShipHub")
		req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		if etag != "" {
			req.Header.Set("If-None-Match", etag)
		}
		resp, err := g.http.Do(req)
		if err != nil {
			var transport *url.Error
			if attempt < 2 && errors.As(err, &transport) && ctx.Err() == nil {
				var network net.Error
				if errors.As(transport.Err, &network) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
					select {
					case <-time.After(time.Duration(attempt+1) * 300 * time.Millisecond):
						continue
					case <-ctx.Done():
						return nil, ctx.Err()
					}
				}
			}
			return nil, fmt.Errorf("GitHub request failed: %w", safeNetworkError(ctx))
		}
		if resp.StatusCode == 200 || resp.StatusCode == 304 {
			return resp, nil
		}
		failure := apiError(resp)
		resp.Body.Close()
		delay := time.Duration(attempt+1) * 300 * time.Millisecond
		if raw := resp.Header.Get("Retry-After"); raw != "" {
			if secs, err := strconv.Atoi(raw); err == nil && secs >= 0 {
				if secs > 5 {
					return nil, failure
				}
				delay = time.Duration(secs) * time.Second
			}
		}
		if attempt >= 2 || (resp.StatusCode < 500 && resp.StatusCode != 429 && resp.Header.Get("Retry-After") == "") {
			return nil, failure
		}
		timer := time.NewTimer(delay)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		}
	}
}

func safeNetworkError(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return errors.New("connection to upstream failed")
}

func (g *Client) metadata(ctx context.Context, endpoint string, out any) error {
	key := g.cacheKey(ctx, endpoint)
	g.mu.Lock()
	old := g.cache[key]
	g.mu.Unlock()
	resp, err := g.get(ctx, endpoint, "application/vnd.github+json", old.etag)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == 304 {
		return json.Unmarshal(old.body, out)
	}
	body, err := readBounded(resp.Body, maxMetadata)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(body, out); err != nil {
		return errors.New("invalid GitHub API JSON")
	}
	if etag := resp.Header.Get("ETag"); etag != "" && len(body) <= 4<<20 {
		g.mu.Lock()
		if g.bytes+len(body) > 8<<20 || len(g.cache) >= 128 {
			g.cache = make(map[string]cachedResponse)
			g.bytes = 0
		}
		g.bytes += len(body) - len(g.cache[key].body)
		g.cache[key] = cachedResponse{etag, body}
		g.mu.Unlock()
	}
	return nil
}

func readBounded(src io.Reader, max int64) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(src, max+1))
	if err == nil && int64(len(raw)) > max {
		err = errors.New("GitHub file exceeds its size limit")
	}
	return raw, err
}

type Repository struct {
	FullName      string `json:"full_name"`
	DefaultBranch string `json:"default_branch"`
	Private       bool   `json:"private"`
}

func (g *Client) DefaultBranch(ctx context.Context, repo string) (string, error) {
	var out Repository
	err := g.metadata(ctx, "/repos/"+repo, &out)
	if err == nil && out.DefaultBranch == "" {
		err = errors.New("GitHub repository has no default branch")
	}
	return out.DefaultBranch, err
}

type Release struct {
	ID          int64     `json:"id"`
	Tag         string    `json:"tag_name"`
	Name        string    `json:"name"`
	Body        string    `json:"body"`
	Prerelease  bool      `json:"prerelease"`
	Draft       bool      `json:"draft"`
	PublishedAt time.Time `json:"published_at"`
	CreatedAt   time.Time `json:"created_at"`
	Assets      []Asset   `json:"assets"`
}

type Asset struct {
	ID          int64     `json:"id"`
	Name        string    `json:"name"`
	Size        int64     `json:"size"`
	ContentType string    `json:"content_type"`
	Digest      string    `json:"digest"`
	State       string    `json:"state"`
	UpdatedAt   time.Time `json:"updated_at"`
}

func (g *Client) Releases(ctx context.Context, repo string) ([]Release, error) {
	var releases []Release
	for page := 1; page <= 100; page++ {
		var items []Release
		err := g.metadata(ctx, fmt.Sprintf("/repos/%s/releases?per_page=100&page=%d", repo, page), &items)
		if err != nil {
			return nil, err
		}
		releases = append(releases, items...)
		if len(items) < 100 {
			return releases, nil
		}
	}
	return nil, errors.New("GitHub release pagination limit exceeded")
}

func (g *Client) Release(ctx context.Context, repo string, id int64) (Release, error) {
	var r Release
	err := g.metadata(ctx, fmt.Sprintf("/repos/%s/releases/%d", repo, id), &r)
	return r, err
}

func (g *Client) OpenAsset(ctx context.Context, repo string, id int64) (io.ReadCloser, error) {
	return g.openAsset(ctx, repo, id, false)
}

// OpenPackage is only used with a mandatory manifest size and digest. A JSON
// attachment is legitimate here, and API metadata cannot pass those checks.
func (g *Client) OpenPackage(ctx context.Context, repo string, id int64) (io.ReadCloser, error) {
	return g.openAsset(ctx, repo, id, true)
}

func (g *Client) openAsset(ctx context.Context, repo string, id int64, allowJSON bool) (io.ReadCloser, error) {
	resp, err := g.get(ctx, fmt.Sprintf("/repos/%s/releases/assets/%d", repo, id), "application/octet-stream", "")
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK || (!allowJSON && strings.Contains(resp.Header.Get("Content-Type"), "application/json")) {
		resp.Body.Close()
		// GitHub returns asset metadata when the caller cannot obtain a binary response.
		return nil, errors.New("GITHUB_AUTH_FAILED: GitHub did not return asset bytes")
	}
	return resp.Body, nil
}

func (g *Client) ReadAsset(ctx context.Context, repo string, id, max int64) ([]byte, error) {
	body, err := g.OpenAsset(ctx, repo, id)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	return readBounded(body, max)
}

type TreeEntry struct {
	Path string `json:"path"`
	Type string `json:"type"`
	Mode string `json:"mode"`
	SHA  string `json:"sha"`
	Size int64  `json:"size"`
}

type Tree struct {
	Entries   []TreeEntry `json:"tree"`
	Truncated bool        `json:"truncated"`
	Commit    string      `json:"-"`
	Date      time.Time   `json:"-"`
	Branch    string      `json:"-"`
}

func (g *Client) Tree(ctx context.Context, repo, branch string) (Tree, error) {
	if branch == "" {
		b, err := g.DefaultBranch(ctx, repo)
		if err != nil {
			return Tree{}, err
		}
		branch = b
	}
	var ref struct {
		SHA    string `json:"sha"`
		Commit struct {
			Tree struct {
				SHA string `json:"sha"`
			} `json:"tree"`
			Committer struct {
				Date time.Time `json:"date"`
			} `json:"committer"`
		} `json:"commit"`
	}
	if err := g.metadata(ctx, "/repos/"+repo+"/commits/"+url.PathEscape(branch), &ref); err != nil {
		return Tree{}, err
	}
	if ref.SHA == "" || ref.Commit.Tree.SHA == "" {
		return Tree{}, errors.New("GitHub commit has no tree SHA")
	}
	root := "/repos/" + repo + "/git/trees/"
	var out Tree
	if err := g.metadata(ctx, root+url.PathEscape(ref.Commit.Tree.SHA)+"?recursive=1", &out); err != nil {
		return Tree{}, err
	}
	if out.Truncated {
		out.Entries = nil
		var count int
		var walk func(string, string, int) error
		walk = func(sha, prefix string, depth int) error {
			count++
			if count > 10000 || depth > 64 || len(out.Entries) > 150000 {
				return errors.New("GitHub tree traversal limit exceeded")
			}
			var tree Tree
			if err := g.metadata(ctx, root+url.PathEscape(sha), &tree); err != nil {
				return err
			}
			if tree.Truncated {
				return errors.New("GitHub returned a truncated non-recursive tree")
			}
			for _, entry := range tree.Entries {
				entry.Path = prefix + entry.Path
				if entry.Type == "tree" {
					if err := walk(entry.SHA, entry.Path+"/", depth+1); err != nil {
						return err
					}
				} else {
					out.Entries = append(out.Entries, entry)
				}
			}
			return nil
		}
		if err := walk(ref.Commit.Tree.SHA, "", 0); err != nil {
			return Tree{}, err
		}
		out.Truncated = false
	}
	out.Commit, out.Date, out.Branch = ref.SHA, ref.Commit.Committer.Date, branch
	return out, nil
}

func (g *Client) OpenBlob(ctx context.Context, repo, sha string) (io.ReadCloser, error) {
	resp, err := g.get(ctx, "/repos/"+repo+"/git/blobs/"+url.PathEscape(sha), "application/vnd.github.raw+json", "")
	if err != nil {
		return nil, err
	}
	if strings.Contains(resp.Header.Get("Content-Type"), "application/json") {
		defer resp.Body.Close()
		raw, err := readBounded(resp.Body, maxMetadata)
		if err != nil {
			return nil, err
		}
		var blob struct{ Encoding, Content string }
		if json.Unmarshal(raw, &blob) == nil && blob.Encoding == "base64" {
			return io.NopCloser(base64.NewDecoder(base64.StdEncoding, strings.NewReader(blob.Content))), nil
		}
		return io.NopCloser(bytes.NewReader(raw)), nil
	}
	return resp.Body, nil
}

func (g *Client) ReadBlob(ctx context.Context, repo, sha string, max int64) ([]byte, error) {
	body, err := g.OpenBlob(ctx, repo, sha)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	return readBounded(body, max)
}
