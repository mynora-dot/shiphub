package api

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"shiphub/internal/config"
	"shiphub/internal/db"
	"shiphub/internal/github"
	"shiphub/internal/storage"
	"shiphub/internal/store"
)

const maxSharedAssetUploadBytes = 50 << 20 // 50 MiB

func (s *Server) getSharedRepo(c *gin.Context) {
	Success(c, http.StatusOK, s.Config.Get().SharedAssetsRepo)
}

func (s *Server) updateSharedRepo(c *gin.Context) {
	var body struct {
		Enabled       bool   `json:"enabled"`
		Repo          string `json:"repo"`
		Branch        string `json:"branch"`
		Private       bool   `json:"private"`
		GitHubTokenID string `json:"github_token_id"`
	}
	if !decode(c, &body, 8<<10, false) {
		return
	}
	body.Repo = strings.TrimSpace(body.Repo)
	body.Branch = strings.TrimSpace(body.Branch)
	body.GitHubTokenID = strings.TrimSpace(body.GitHubTokenID)

	if body.GitHubTokenID != "" {
		if _, err := s.DB.GetGitHubToken(c.Request.Context(), body.GitHubTokenID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				invalid(c, "github_token_id does not exist")
				return
			}
			fail(c, err)
			return
		}
	}

	err := s.Config.Edit(func(cfg *config.Config) error {
		cfg.SharedAssetsRepo.Enabled = body.Enabled
		cfg.SharedAssetsRepo.Repo = body.Repo
		cfg.SharedAssetsRepo.Branch = body.Branch
		cfg.SharedAssetsRepo.Private = body.Private
		cfg.SharedAssetsRepo.GitHubTokenID = body.GitHubTokenID
		return nil
	})
	if err != nil {
		s.configError(c, err)
		return
	}
	Success(c, http.StatusOK, s.Config.Get().SharedAssetsRepo)
}

func (s *Server) resolveTokenForAPI(ctx context.Context, tokenID string) (string, error) {
	tokenID = strings.TrimSpace(tokenID)
	if tokenID == "" {
		return s.Env.GitHubToken, nil
	}
	rec, err := s.DB.GetGitHubToken(ctx, tokenID)
	if err != nil {
		return "", err
	}
	return db.DecryptGitHubToken(s.Env.HMACSecret, rec.ID, rec.TokenEnc)
}

func (s *Server) publishSharedAsset(c *gin.Context) {
	cfg := s.Config.Get()
	sharedRepo := cfg.SharedAssetsRepo
	if !sharedRepo.Enabled || strings.TrimSpace(sharedRepo.Repo) == "" {
		invalid(c, "请先启用并配置共享资源仓（shared_assets_repo）")
		return
	}

	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxSharedAssetUploadBytes+(4<<20))
	if err := c.Request.ParseMultipartForm(8 << 20); err != nil {
		var large *http.MaxBytesError
		if errors.As(err, &large) {
			invalid(c, "上传文件超过大小限制（最大 50 MiB）")
			return
		}
		invalid(c, "无效的表单数据："+err.Error())
		return
	}
	if c.Request.MultipartForm != nil {
		defer c.Request.MultipartForm.RemoveAll()
	}

	metaRaw := strings.TrimSpace(c.Request.FormValue("metadata"))
	if metaRaw == "" {
		invalid(c, "metadata 不能为空")
		return
	}
	var meta struct {
		ID            string              `json:"id"`
		Name          string              `json:"name"`
		Category      string              `json:"category"`
		Version       string              `json:"version"`
		Author        string              `json:"author"`
		Description   string              `json:"description"`
		Platforms     []string            `json:"platforms"`
		Tags          []string            `json:"tags"`
		Compatibility store.Compatibility `json:"compatibility"`
		Preview       store.Preview       `json:"preview"`
		Payload       json.RawMessage     `json:"payload"`
		Storage       string              `json:"storage"`
		GitHubTokenID string              `json:"github_token_id"`
		CommitMessage string              `json:"commit_message"`
	}
	if err := json.Unmarshal([]byte(metaRaw), &meta); err != nil {
		invalid(c, "metadata JSON 解析失败："+err.Error())
		return
	}
	meta.ID = strings.TrimSpace(meta.ID)
	meta.Name = strings.TrimSpace(meta.Name)
	meta.Category = strings.TrimSpace(meta.Category)
	meta.Version = strings.TrimSpace(meta.Version)
	meta.Author = strings.TrimSpace(meta.Author)
	meta.Description = strings.TrimSpace(meta.Description)
	meta.Storage = strings.TrimSpace(meta.Storage)
	meta.GitHubTokenID = strings.TrimSpace(meta.GitHubTokenID)
	meta.CommitMessage = strings.TrimSpace(meta.CommitMessage)

	if !store.Category(meta.Category) {
		invalid(c, "不支持的资源分类，必须是 theme、font、plugin 或 rule")
		return
	}
	if !store.ID(meta.ID) {
		invalid(c, "资源 ID 格式无效，仅支持小写字母、数字及 ._-，且以字母或数字开头")
		return
	}

	// Check local DB conflict for same category & ID before reading/uploading.
	var exists bool
	if err := s.DB.Read.QueryRowContext(c.Request.Context(),
		`SELECT EXISTS(SELECT 1 FROM store_assets WHERE app_id='*' AND category=? AND asset_id=? AND status!='archived')`,
		meta.Category, meta.ID).Scan(&exists); err != nil {
		fail(c, err)
		return
	}
	if exists {
		Failure(c, http.StatusConflict, Invalid, fmt.Sprintf("分类 %s 下已存在 ID 为 %q 的共享资源", meta.Category, meta.ID))
		return
	}

	file, header, err := c.Request.FormFile("file")
	if err != nil {
		invalid(c, "请上传资源包文件")
		return
	}
	defer file.Close()

	fileName := path.Base(strings.ReplaceAll(strings.TrimSpace(header.Filename), "\\", "/"))
	if fileName == "" || fileName == "." || fileName == ".." || strings.EqualFold(fileName, "manifest.json") || !storage.ValidKey(fileName) {
		invalid(c, "资源包文件名不合法")
		return
	}

	artifactBytes, err := io.ReadAll(io.LimitReader(file, maxSharedAssetUploadBytes+1))
	if err != nil {
		invalid(c, "读取上传文件失败")
		return
	}
	if len(artifactBytes) == 0 {
		invalid(c, "上传的资源包不能为空文件")
		return
	}
	if int64(len(artifactBytes)) > maxSharedAssetUploadBytes {
		invalid(c, "上传文件超过大小限制（最大 50 MiB）")
		return
	}

	sum := sha256.Sum256(artifactBytes)
	shaHex := hex.EncodeToString(sum[:])

	if meta.Platforms == nil {
		meta.Platforms = []string{}
	}
	if meta.Tags == nil {
		meta.Tags = []string{}
	}
	if meta.Preview.Icon == "" && meta.Preview.IconURL == "" {
		switch meta.Category {
		case "theme":
			meta.Preview.Icon = "palette"
		case "font":
			meta.Preview.Icon = "type"
		case "plugin":
			meta.Preview.Icon = "puzzle"
		default:
			meta.Preview.Icon = "sliders"
		}
	}

	manifest := store.Manifest{
		SchemaVersion: 1,
		ID:            meta.ID,
		AppID:         "*",
		Scope:         "shared",
		Category:      meta.Category,
		Name:          meta.Name,
		Version:       meta.Version,
		Author:        meta.Author,
		Description:   meta.Description,
		Platforms:     meta.Platforms,
		Tags:          meta.Tags,
		Compatibility: meta.Compatibility,
		Preview:       meta.Preview,
		Payload:       meta.Payload,
		Artifact: store.Artifact{
			File:    fileName,
			Size:    int64(len(artifactBytes)),
			SHA256:  shaHex,
			Storage: meta.Storage,
		},
		UpdatedAt: time.Now().UTC(),
	}

	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		fail(c, err)
		return
	}
	manifestBytes = append(manifestBytes, '\n')

	// Validate manifest using the exact same parser used by GitOps sync.
	if _, err := store.Parse(manifestBytes, "shared", meta.Category, meta.ID); err != nil {
		invalid(c, err.Error())
		return
	}

	// Resolve GitHub token (override > shared_assets_repo.github_token_id > env token).
	tokenID := meta.GitHubTokenID
	if tokenID == "" {
		tokenID = sharedRepo.GitHubTokenID
	}
	tok, err := s.resolveTokenForAPI(c.Request.Context(), tokenID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			invalid(c, "所选 GitHub 凭证不存在")
			return
		}
		fail(c, err)
		return
	}
	if strings.TrimSpace(tok) == "" {
		invalid(c, "未配置可用的 GitHub 凭证，请先在「GitHub 凭证」中添加有写权限的 Token")
		return
	}

	dir := path.Join("shared", meta.Category, meta.ID)
	commitMsg := meta.CommitMessage
	if commitMsg == "" {
		commitMsg = fmt.Sprintf("feat(shared): publish %s/%s v%s", meta.Category, meta.ID, meta.Version)
	}

	ghCtx := github.WithToken(c.Request.Context(), tok)
	commitRes, err := s.GitHub.CommitFiles(ghCtx, sharedRepo.Repo, sharedRepo.Branch, dir, commitMsg, []github.CommitFile{
		{Path: path.Join(dir, "manifest.json"), Content: manifestBytes},
		{Path: path.Join(dir, fileName), Content: artifactBytes},
	})
	if err != nil {
		if errors.Is(err, github.ErrConflict) {
			Failure(c, http.StatusConflict, Invalid, fmt.Sprintf("仓库分支 %s 中已存在目录 %s，请更换资源 ID", sharedRepo.Branch, dir))
			return
		}
		var apiErr *github.APIError
		if errors.As(err, &apiErr) {
			if apiErr.Status == http.StatusUnauthorized || apiErr.Status == http.StatusForbidden {
				Failure(c, http.StatusForbidden, Forbidden, "GitHub 凭证无权写入目标仓库或分支："+apiErr.Error())
				return
			}
			if apiErr.Status == http.StatusNotFound {
				Failure(c, http.StatusBadRequest, Invalid, "目标仓库或分支不存在，或凭证无权访问："+apiErr.Error())
				return
			}
			Failure(c, http.StatusBadGateway, Upstream, "GitHub 提交失败："+apiErr.Error())
			return
		}
		Failure(c, http.StatusBadGateway, Upstream, "GitHub 提交失败："+err.Error())
		return
	}

	// Trigger existing shared_assets sync task after Git commit succeeds.
	syncTasks := Tasks(cfg, "shared_assets", "store_assets", "manual")
	jobIDs, syncErr := s.Jobs.Enqueue(c.Request.Context(), syncTasks, nil)
	syncPayload := gin.H{
		"enqueued": syncErr == nil && len(jobIDs) > 0,
		"job_ids":  jobIDs,
		"target":   "shared_assets",
	}
	if syncErr != nil {
		syncPayload["error"] = syncErr.Error()
	}

	Success(c, http.StatusCreated, gin.H{
		"asset": gin.H{
			"id":          meta.ID,
			"name":        meta.Name,
			"category":    meta.Category,
			"version":     meta.Version,
			"scope":       "shared",
			"app_id":      "*",
			"file_name":   fileName,
			"size_bytes":  int64(len(artifactBytes)),
			"sha256":      shaHex,
			"target_path": dir,
		},
		"git": gin.H{
			"ok":         true,
			"repo":       commitRes.Repo,
			"branch":     commitRes.Branch,
			"commit_sha": commitRes.CommitSHA,
			"html_url":   commitRes.HTMLURL,
			"paths":      commitRes.Paths,
		},
		"sync": syncPayload,
	})
}
