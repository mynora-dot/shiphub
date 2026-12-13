package api

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"shiphub/internal/config"
	"shiphub/internal/db"
	"shiphub/internal/github"
)

type githubTokenView struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	OwnerHint  string    `json:"owner_hint"`
	TokenHint  string    `json:"token_hint"`
	UsedByApps []string  `json:"used_by_apps"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

func (s *Server) githubTokens(c *gin.Context) {
	items, err := s.DB.ListGitHubTokens(c.Request.Context())
	if err != nil {
		fail(c, err)
		return
	}
	cfg := s.Config.Get()
	used := map[string][]string{}
	if cfg != nil {
		for _, app := range cfg.Apps {
			if app.GitHubTokenID != "" {
				used[app.GitHubTokenID] = append(used[app.GitHubTokenID], app.ID)
			}
		}
		if cfg.GlobalDocs.Enabled && cfg.GlobalDocs.GitHubTokenID != "" {
			used[cfg.GlobalDocs.GitHubTokenID] = append(used[cfg.GlobalDocs.GitHubTokenID], "global")
		}
		if cfg.SharedAssetsRepo.Enabled && cfg.SharedAssetsRepo.GitHubTokenID != "" {
			used[cfg.SharedAssetsRepo.GitHubTokenID] = append(used[cfg.SharedAssetsRepo.GitHubTokenID], "shared_assets")
		}
	}
	views := make([]githubTokenView, 0, len(items))
	for _, it := range items {
		apps := used[it.ID]
		if apps == nil {
			apps = []string{}
		}
		views = append(views, githubTokenView{
			ID:         it.ID,
			Name:       it.Name,
			OwnerHint:  it.OwnerHint,
			TokenHint:  it.TokenHint,
			UsedByApps: apps,
			CreatedAt:  it.CreatedAt,
			UpdatedAt:  it.UpdatedAt,
		})
	}
	Success(c, http.StatusOK, gin.H{
		"items":             views,
		"env_fallback_set":  strings.TrimSpace(s.Env.GitHubToken) != "",
	})
}

func (s *Server) createGitHubToken(c *gin.Context) {
	var in struct {
		ID        string `json:"id"`
		Name      string `json:"name"`
		OwnerHint string `json:"owner_hint"`
		Token     string `json:"token"`
	}
	if !decode(c, &in, 16<<10, false) {
		return
	}
	in.ID = strings.TrimSpace(in.ID)
	in.Name = strings.TrimSpace(in.Name)
	in.OwnerHint = strings.TrimSpace(in.OwnerHint)
	in.Token = strings.TrimSpace(in.Token)
	if !config.ID(in.ID) {
		invalid(c, "invalid token id (lowercase alphanumeric and hyphens, 2-32 chars)")
		return
	}
	if in.Name == "" {
		invalid(c, "name is required")
		return
	}
	if in.Token == "" {
		invalid(c, "token is required")
		return
	}
	if _, err := s.DB.GetGitHubToken(c.Request.Context(), in.ID); err == nil {
		Failure(c, http.StatusConflict, Invalid, "token id already exists")
		return
	} else if !errors.Is(err, sql.ErrNoRows) {
		fail(c, err)
		return
	}
	enc, err := db.EncryptGitHubToken(s.Env.HMACSecret, in.ID, in.Token)
	if err != nil {
		invalid(c, err.Error())
		return
	}
	rec := db.GitHubTokenRecord{
		ID:        in.ID,
		Name:      in.Name,
		OwnerHint: in.OwnerHint,
		TokenEnc:  enc,
		TokenHint: db.MaskGitHubToken(in.Token),
	}
	if err := s.DB.CreateGitHubToken(c.Request.Context(), rec); err != nil {
		fail(c, err)
		return
	}
	saved, err := s.DB.GetGitHubToken(c.Request.Context(), in.ID)
	if err != nil {
		fail(c, err)
		return
	}
	Success(c, http.StatusCreated, githubTokenView{
		ID:         saved.ID,
		Name:       saved.Name,
		OwnerHint:  saved.OwnerHint,
		TokenHint:  saved.TokenHint,
		UsedByApps: []string{},
		CreatedAt:  saved.CreatedAt,
		UpdatedAt:  saved.UpdatedAt,
	})
}

func (s *Server) updateGitHubToken(c *gin.Context) {
	id := c.Param("token_id")
	if !config.ID(id) {
		invalid(c, "invalid token id")
		return
	}
	var in struct {
		Name      string `json:"name"`
		OwnerHint string `json:"owner_hint"`
		Token     string `json:"token"`
	}
	if !decode(c, &in, 16<<10, false) {
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	in.OwnerHint = strings.TrimSpace(in.OwnerHint)
	in.Token = strings.TrimSpace(in.Token)
	if in.Name == "" {
		invalid(c, "name is required")
		return
	}
	var enc []byte
	var hint string
	if in.Token != "" {
		var err error
		enc, err = db.EncryptGitHubToken(s.Env.HMACSecret, id, in.Token)
		if err != nil {
			invalid(c, err.Error())
			return
		}
		hint = db.MaskGitHubToken(in.Token)
	}
	if err := s.DB.UpdateGitHubToken(c.Request.Context(), id, in.Name, in.OwnerHint, enc, hint); err != nil {
		fail(c, err)
		return
	}
	saved, err := s.DB.GetGitHubToken(c.Request.Context(), id)
	if err != nil {
		fail(c, err)
		return
	}
	Success(c, http.StatusOK, githubTokenView{
		ID:         saved.ID,
		Name:       saved.Name,
		OwnerHint:  saved.OwnerHint,
		TokenHint:  saved.TokenHint,
		UsedByApps: []string{},
		CreatedAt:  saved.CreatedAt,
		UpdatedAt:  saved.UpdatedAt,
	})
}

func (s *Server) deleteGitHubToken(c *gin.Context) {
	id := c.Param("token_id")
	if !config.ID(id) {
		invalid(c, "invalid token id")
		return
	}
	cfg := s.Config.Get()
	if cfg != nil {
		for _, app := range cfg.Apps {
			if app.GitHubTokenID == id {
				invalid(c, "token is currently in use by app "+app.ID)
				return
			}
		}
		if cfg.GlobalDocs.Enabled && cfg.GlobalDocs.GitHubTokenID == id {
			invalid(c, "token is currently in use by global_docs")
			return
		}
		if cfg.SharedAssetsRepo.Enabled && cfg.SharedAssetsRepo.GitHubTokenID == id {
			invalid(c, "token is currently in use by shared_assets_repo")
			return
		}
	}
	if err := s.DB.DeleteGitHubToken(c.Request.Context(), id); err != nil {
		fail(c, err)
		return
	}
	Success(c, http.StatusOK, gin.H{"deleted": id})
}

func (s *Server) testGitHubToken(c *gin.Context) {
	id := c.Param("token_id")
	if !config.ID(id) {
		invalid(c, "invalid token id")
		return
	}
	var in struct {
		Repo string `json:"repo"`
	}
	if !decode(c, &in, 4<<10, true) {
		return
	}
	rec, err := s.DB.GetGitHubToken(c.Request.Context(), id)
	if err != nil {
		fail(c, err)
		return
	}
	plain, err := db.DecryptGitHubToken(s.Env.HMACSecret, rec.ID, rec.TokenEnc)
	if err != nil {
		fail(c, err)
		return
	}
	if s.GitHub == nil {
		invalid(c, "GitHub client is not configured")
		return
	}
	start := time.Now()
	target, err := s.GitHub.VerifyToken(c.Request.Context(), plain, strings.TrimSpace(in.Repo))
	latency := time.Since(start).Milliseconds()
	if err != nil {
		var apiErr *github.APIError
		code := "GITHUB_API_FAILED"
		if errors.As(err, &apiErr) {
			code = apiErr.Code
		}
		Success(c, http.StatusOK, gin.H{
			"ok":         false,
			"latency_ms": latency,
			"error":      err.Error(),
			"error_code": code,
		})
		return
	}
	Success(c, http.StatusOK, gin.H{
		"ok":         true,
		"latency_ms": latency,
		"target":     target,
	})
}
