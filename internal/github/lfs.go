package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

func VerifyLFSPointer(raw []byte, sha string, size int64) bool {
	lines := strings.Split(strings.TrimSpace(strings.ReplaceAll(string(raw), "\r\n", "\n")), "\n")
	return len(lines) == 3 && lines[0] == "version https://git-lfs.github.com/spec/v1" &&
		lines[1] == "oid sha256:"+sha && lines[2] == "size "+strconv.FormatInt(size, 10)
}

// OpenLFS obtains a temporary GitHub LFS URL. Repository manifests cannot choose a network endpoint.
func (g *Client) OpenLFS(ctx context.Context, repo, sha string, size int64) (io.ReadCloser, error) {
	if SHA256(sha) == "" || size <= 0 {
		return nil, errors.New("invalid Git LFS object")
	}
	host := "https://github.com"
	if g.base.Scheme == "http" && loopback(g.base.Hostname()) {
		host = strings.TrimSuffix(g.base.String(), "/")
	}
	payload, _ := json.Marshal(map[string]any{
		"operation": "download", "transfers": []string{"basic"}, "hash_algo": "sha256",
		"objects": []map[string]any{{"oid": sha, "size": size}},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, host+"/"+repo+".git/info/lfs/objects/batch", bytes.NewReader(payload))
	if err != nil {
		return nil, errors.New("invalid Git LFS request")
	}
	req.Header.Set("Accept", "application/vnd.git-lfs+json")
	req.Header.Set("Content-Type", "application/vnd.git-lfs+json")
	if tok := g.tokenFor(ctx); tok != "" {
		req.SetBasicAuth("x-access-token", tok)
	}
	h := *g.http
	h.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := h.Do(req)
	if err != nil {
		return nil, errors.New("GitHub LFS batch request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, apiError(resp)
	}
	raw, err := readBounded(resp.Body, 64<<10)
	if err != nil {
		return nil, err
	}
	var response struct {
		Objects []struct {
			OID     string
			Size    int64
			Actions struct {
				Download struct {
					Href   string
					Header map[string]string
				}
			}
		}
	}
	if err := json.Unmarshal(raw, &response); err != nil || len(response.Objects) != 1 ||
		response.Objects[0].OID != sha || response.Objects[0].Size != size {
		return nil, errors.New("invalid GitHub LFS batch reply")
	}
	download := response.Objects[0].Actions.Download
	u, err := url.Parse(download.Href)
	if err != nil || u.Host == "" || u.User != nil ||
		(u.Scheme != "https" && !(g.base.Scheme == "http" && u.Scheme == "http" && loopback(u.Hostname()))) {
		return nil, errors.New("invalid GitHub LFS download URL")
	}
	req, err = http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, errors.New("invalid GitHub LFS download request")
	}
	for name, value := range download.Header {
		req.Header.Set(name, value)
	}
	resp, err = h.Do(req)
	if err != nil {
		return nil, errors.New("GitHub LFS download failed")
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("GitHub LFS download returned HTTP %d", resp.StatusCode)
	}
	return resp.Body, nil
}
