package api

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"
	"shiphub/internal/config"
	"shiphub/internal/docs"
	"shiphub/internal/github"
	"shiphub/internal/scheduler"
)

func (s *Server) githubWebhook(c *gin.Context) {
	raw, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, github.MaxWebhookBytes))
	if err != nil {
		Failure(c, http.StatusRequestEntityTooLarge, Invalid, "GitHub payload exceeds 5 MiB or is unreadable")
		return
	}
	if !github.Verify(s.Env.WebhookSecret, c.GetHeader("X-Hub-Signature-256"), raw) {
		Failure(c, http.StatusForbidden, Forbidden, "invalid GitHub webhook signature")
		return
	}
	var payload github.Event
	if err := json.Unmarshal(raw, &payload); err != nil {
		invalid(c, "invalid GitHub webhook payload")
		return
	}
	event := c.GetHeader("X-GitHub-Event")
	delivery := c.GetHeader("X-GitHub-Delivery")
	if len(delivery) > 128 || delivery == "" {
		delivery = fmt.Sprintf("%x", sha256.Sum256(raw))
	}
	tasks := webhookTasks(s.Config.Get(), event, payload)
	ids, err := s.Jobs.Enqueue(c.Request.Context(), tasks,
		&scheduler.Receipt{Delivery: delivery, Event: event, Repo: payload.Repository.FullName, Action: payload.Action})
	if err != nil {
		fail(c, err)
		return
	}
	Success(c, http.StatusAccepted, gin.H{"job_ids": ids})
}

func webhookTasks(cfg *config.Config, event string, payload github.Event) []scheduler.Task {
	var tasks []scheduler.Task
	repo := payload.Repository.FullName
	add := func(target, kind string, releaseID int64) {
		tasks = append(tasks, scheduler.Task{Target: target, Kind: kind, Trigger: "webhook",
			Repo: repo, ReleaseID: releaseID, Action: payload.Action})
	}
	for _, app := range cfg.Apps {
		if !app.Active() {
			continue
		}
		switch event {
		case "release":
			if app.Modules.Updates && strings.EqualFold(app.Repo, repo) && payload.Release.ID > 0 &&
				slices.Contains([]string{"published", "edited", "deleted", "prereleased", "prerelease", "released", "unpublished"}, payload.Action) {
				add(app.ID, "release", payload.Release.ID)
			}
		case "push":
			if app.Modules.Store && strings.EqualFold(app.AssetsRepo, repo) && payload.BranchMatches(app.AssetsBranch) {
				add(app.ID, "store_assets", 0)
			}
			if app.Modules.Docs && strings.EqualFold(app.Repo, repo) && payload.BranchMatches(app.Branch) && pushedDocs(payload, app.DocPaths) {
				add(app.ID, "docs", 0)
			}
		}
	}
	if event == "push" {
		if source := cfg.SharedAssetsRepo; source.Enabled && strings.EqualFold(source.Repo, repo) && payload.BranchMatches(source.Branch) {
			add("shared_assets", "store_assets", 0)
		}
		if source := cfg.GlobalDocs; source.Enabled && strings.EqualFold(source.Repo, repo) &&
			payload.BranchMatches(source.Branch) && pushedDocs(payload, source.DocPaths) {
			add("global", "docs", 0)
		}
	}
	return tasks
}

func pushedDocs(event github.Event, paths []string) bool {
	if event.Created || event.Forced {
		return true
	}
	for _, changes := range event.Commits {
		for _, file := range slices.Concat(changes.Added, changes.Modified, changes.Removed) {
			if docs.Matches(file, paths) {
				return true
			}
		}
	}
	return false
}
