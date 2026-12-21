package update

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/Masterminds/semver/v3"
	"golang.org/x/sync/singleflight"
	"shiphub/internal/config"
	"shiphub/internal/db"
	"shiphub/internal/github"
	"shiphub/internal/storage"
	"shiphub/internal/token"
)

var ErrChannel = errors.New("update channel is not enabled")

type Service struct {
	DB              *db.DB
	Config          func() *config.Config
	Storage         *storage.Manager
	GitHub          *github.Client
	Signer          *token.Signer
	Metrics         *db.Metrics
	PublicURL       string
	Context         context.Context
	TransferTimeout time.Duration

	StoreDownload func(context.Context, int64) (Download, error)
	ResolveToken  func(context.Context, string) (string, error)
	Retry         func(string)
	OnDownload    func(ip, appID, fileName string, bytes int64, offloaded bool)
	flights       singleflight.Group
}

type Query struct {
	Platform string
	Arch     string
	Channel  string
	Current  string
	Device   string
	Adapter  string
	Formats  []string
}

type Result struct {
	AppID        string    `json:"app_id"`
	HasUpdate    bool      `json:"has_update"`
	ForceUpdate  bool      `json:"force_update"`
	MinSupported string    `json:"min_supported_version"`
	Latest       string    `json:"latest_version,omitempty"`
	Tag          string    `json:"tag_name,omitempty"`
	Channel      string    `json:"channel"`
	Published    time.Time `json:"published_at,omitempty"`
	Changelog    string    `json:"changelog,omitempty"`
	Asset        *Asset    `json:"asset,omitempty"`
}

type Asset struct {
	ID        int64     `json:"-"`
	FileName  string    `json:"file_name"`
	Platform  string    `json:"platform"`
	Arch      string    `json:"arch"`
	Size      int64     `json:"size_bytes"`
	SHA256    string    `json:"sha256"`
	Storage   string    `json:"storage"`
	URL       string    `json:"download_url"`
	Expires   time.Time `json:"expires_at"`
	Format    string    `json:"-"`
	SHA512    string    `json:"-"`
	Signature string    `json:"signature,omitempty"`
	Revision  string    `json:"-"`
}

func (s *Service) Link(kind string, id int64, revision string) (string, time.Time) {
	value, expires := s.Signer.Issue(kind, id, revision)
	return s.PublicURL + "/api/v1/dl/" + value, expires
}

func (s *Service) Latest(ctx context.Context, a config.App, q Query) (Result, error) {
	out := Result{AppID: a.ID, Channel: q.Channel, MinSupported: a.MinSupported[q.Platform]}
	if len(a.Channels) != 0 && !slices.Contains(a.Channels, q.Channel) {
		return out, ErrChannel
	}
	if q.Channel == "beta" && a.BetaMode == "whitelist" {
		var allowed int
		if q.Device != "" {
			err := s.DB.Read.QueryRowContext(ctx, `SELECT 1 FROM beta_whitelist WHERE app_id=? AND device_id=?`, a.ID, q.Device).Scan(&allowed)
			if err != nil && err != sql.ErrNoRows {
				return out, err
			}
		}
		if allowed == 0 {
			q.Channel, out.Channel = "stable", "stable"
			if len(a.Channels) != 0 && !slices.Contains(a.Channels, "stable") {
				return out, nil
			}
		}
	}
	if len(a.Platforms) != 0 && !slices.Contains(a.Platforms, q.Platform) {
		return out, nil
	}
	rows, err := s.DB.Read.QueryContext(ctx, `
		SELECT r.version,r.tag_name,r.channel,r.published_at,r.changelog,r.rollout_percent,ra.id,ra.file_name,
		ra.platform,ra.arch,ra.size_bytes,ra.sha256,ra.storage_provider,ra.file_format,ra.sha512,ra.signature,ra.source_revision
		FROM releases r JOIN release_assets ra ON ra.release_id=r.id
		WHERE r.app_id=? AND r.status='active' AND r.retention_pruned=0 AND (r.channel='stable' OR ?='beta')
		AND (ra.platform=? OR ra.platform='universal') AND (ra.arch=? OR ra.arch='universal')
		AND length(ra.sha256)=64 AND (ra.sync_status<>'failed' OR ra.sha512<>'')`, a.ID, q.Channel, q.Platform, q.Arch)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	var best *semver.Version
	var bestRank int
	for rows.Next() {
		var candidate Result
		var asset Asset
		var rollout int
		if err := rows.Scan(&candidate.Latest, &candidate.Tag, &candidate.Channel, &candidate.Published,
			&candidate.Changelog, &rollout, &asset.ID, &asset.FileName, &asset.Platform, &asset.Arch, &asset.Size,
			&asset.SHA256, &asset.Storage, &asset.Format, &asset.SHA512, &asset.Signature, &asset.Revision); err != nil {
			return out, err
		}
		if rollout > 0 && rollout < 100 && !inRolloutBucket(a.ID, candidate.Tag, q.Device, rollout) {
			continue
		}
		version, err := config.Version(candidate.Latest)
		if err != nil || github.SHA256(asset.SHA256) == "" {
			continue
		}
		rank := preference(q, asset)
		if rank == 0 {
			continue
		}
		if best != nil && (version.LessThan(best) || (version.Equal(best) &&
			(rank < bestRank || (rank == bestRank && asset.ID > out.Asset.ID)))) {
			continue
		}
		best, bestRank = version, rank
		out.Latest, out.Tag, out.Channel, out.Published, out.Changelog, out.Asset =
			candidate.Latest, candidate.Tag, candidate.Channel, candidate.Published, candidate.Changelog, &asset
	}
	if err := rows.Err(); err != nil || best == nil {
		return out, err
	}
	rows.Close()
	out.Asset.URL, out.Asset.Expires = s.Link("release", out.Asset.ID, out.Asset.Revision)
	current, err := config.Version(q.Current)
	if q.Current != "" && err != nil {
		return out, err
	}
	out.HasUpdate = current == nil || best.GreaterThan(current)
	if current == nil || !out.HasUpdate {
		return out, nil
	}
	if min, err := config.Version(out.MinSupported); err == nil && current.LessThan(min) {
		out.ForceUpdate = true
		return out, nil
	}
	// Retiring an artifact must not remove a mandatory upgrade boundary for older clients.
	markers, err := s.DB.Read.QueryContext(ctx, `SELECT version FROM releases WHERE app_id=? AND status='active'
		AND force_update=1 AND (channel='stable' OR ?='beta')`, a.ID, q.Channel)
	if err != nil {
		return out, err
	}
	defer markers.Close()
	for markers.Next() {
		var raw string
		if err := markers.Scan(&raw); err != nil {
			return out, err
		}
		version, err := config.Version(raw)
		if err == nil && version.GreaterThan(current) && !version.GreaterThan(best) {
			out.ForceUpdate = true
			break
		}
	}
	return out, markers.Err()
}

func preference(q Query, asset Asset) int {
	// A newer archive must not hide an older installer the client can open.
	if len(q.Formats) > 0 && !slices.Contains(q.Formats, asset.Format) {
		return 0
	}
	name := strings.ToLower(asset.FileName)
	var format int
	switch q.Adapter {
	case "tauri":
		if asset.Signature == "" || !slices.Contains([]string{"zip", "gz", "msi", "exe", "appimage"}, asset.Format) {
			return 0
		}
		format = 1
		if strings.HasSuffix(name, ".app.tar.gz") || strings.HasSuffix(name, ".appimage.tar.gz") {
			format = 2
		}
	case "electron":
		if asset.SHA512 == "" {
			return 0
		}
		want := map[string]string{"windows": "exe", "macos": "zip", "linux": "appimage"}[q.Platform]
		if want == "" || asset.Format != want || strings.HasSuffix(name, ".app.tar.gz") {
			return 0
		}
		format = 1
	case "sparkle":
		if asset.Signature == "" || !slices.Contains([]string{"zip", "dmg", "pkg", "gz"}, asset.Format) {
			return 0
		}
		format = 1
	default:
		format = 1
		if slices.Contains([]string{"apk", "ipa", "dmg", "exe", "appimage"}, asset.Format) {
			format = 2
		}
	}
	rank := format
	if asset.Platform == q.Platform {
		rank += 8
	}
	if asset.Arch == q.Arch {
		rank += 4
	}
	return rank
}

type Download struct {
	AppID, Filename, ContentType, SHA256, Storage, Key, Status, Revision string
	ProviderRevision                                                     string
	Size                                                                 int64
	Open                                                                 func(context.Context) (io.ReadCloser, error)
}

func (s *Service) releaseDownload(ctx context.Context, id int64) (Download, error) {
	var d Download
	var repo string
	var githubID int64
	err := s.DB.Read.QueryRowContext(ctx, `SELECT a.app_id,a.file_name,a.content_type,a.sha256,a.storage_provider,a.object_key,
		a.sync_status,a.source_revision,a.size_bytes,app.repo,a.github_asset_id,a.provider_revision FROM release_assets a
		JOIN releases r ON r.id=a.release_id JOIN apps app ON app.id=a.app_id
		WHERE a.id=? AND r.status='active' AND r.retention_pruned=0 AND app.enabled=1`, id).
		Scan(&d.AppID, &d.Filename, &d.ContentType, &d.SHA256, &d.Storage, &d.Key, &d.Status, &d.Revision, &d.Size, &repo, &githubID, &d.ProviderRevision)
	if err != nil {
		return d, err
	}
	app, ok := s.Config().App(d.AppID)
	if !ok || !app.Active() || !app.Modules.Updates || !strings.EqualFold(repo, app.Repo) {
		return Download{}, sql.ErrNoRows
	}
	d.Open = func(ctx context.Context) (io.ReadCloser, error) { return s.GitHub.OpenAsset(ctx, repo, githubID) }
	return d, nil
}

// inRolloutBucket deterministically maps (appID, tag, deviceID) to [0, 99]
// so phased rollout percentages are sticky per device.
func inRolloutBucket(appID, tag, deviceID string, percent int) bool {
	if percent >= 100 {
		return true
	}
	if percent <= 0 || strings.TrimSpace(deviceID) == "" {
		return false
	}
	sum := sha256.Sum256([]byte(appID + "\x00" + tag + "\x00" + strings.TrimSpace(deviceID)))
	bucket := int(binary.BigEndian.Uint32(sum[:4]) % 100)
	return bucket < percent
}

func validateAsset(a Download) error {
	if a.Size <= 0 || github.SHA256(a.SHA256) == "" || !storage.ValidKey(a.Key) {
		return fmt.Errorf("artifact is not ready")
	}
	return nil
}
