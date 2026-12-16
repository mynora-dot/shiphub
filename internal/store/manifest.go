package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"shiphub/internal/config"
	"shiphub/internal/github"
	"shiphub/internal/storage"
)

const MaxManifest = 128 << 10
const MaxPreview = 100 << 10

var (
	slug   = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	lucide = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)
	color  = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
)

type Manifest struct {
	SchemaVersion int             `json:"schema_version"`
	ID            string          `json:"id"`
	AppID         string          `json:"app_id"`
	Scope         string          `json:"scope"`
	Category      string          `json:"category"`
	Name          string          `json:"name"`
	Version       string          `json:"version"`
	Author        string          `json:"author,omitempty"`
	Description   string          `json:"description,omitempty"`
	Platforms     []string        `json:"platforms"`
	Tags          []string        `json:"tags"`
	Compatibility Compatibility   `json:"compatibility"`
	Preview       Preview         `json:"preview"`
	Payload       json.RawMessage `json:"payload"`
	Artifact      Artifact        `json:"artifact"`
	UpdatedAt     time.Time       `json:"updated_at,omitempty"`
}

type Compatibility struct {
	Min string `json:"min_app_version,omitempty"`
	Max string `json:"max_app_version,omitempty"`
}

type Preview struct {
	Icon        string   `json:"icon,omitempty"`
	IconURL     string   `json:"icon_url,omitempty"`
	Swatches    []string `json:"swatches,omitempty"`
	Screenshots []string `json:"screenshots,omitempty"`
}

type Artifact struct {
	File          string `json:"file"`
	Size          int64  `json:"size_bytes"`
	SHA256        string `json:"sha256"`
	Storage       string `json:"storage,omitempty"`
	GitHubAssetID int64  `json:"github_release_asset_id,omitempty"`
}

func (a *Artifact) UnmarshalJSON(raw []byte) error {
	type fields Artifact
	var input struct {
		fields
		LegacyID *int64 `json:"github_asset_id"`
	}
	if err := decode(raw, &input); err != nil {
		return err
	}
	if input.LegacyID != nil {
		if input.GitHubAssetID != 0 && input.GitHubAssetID != *input.LegacyID {
			return errors.New("artifact: conflicting GitHub release asset IDs")
		}
		input.GitHubAssetID = *input.LegacyID
	}
	*a = Artifact(input.fields)
	return nil
}

func Category(s string) bool { return slices.Contains([]string{"theme", "font", "plugin", "rule"}, s) }
func ID(s string) bool       { return slug.MatchString(s) }

func decode(raw []byte, target any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(target); err != nil {
		return err
	}
	if d.Decode(new(any)) != io.EOF {
		return errors.New("expected one JSON object")
	}
	return nil
}

func decodePayload(raw []byte, target any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	if err := d.Decode(target); err != nil {
		return err
	}
	if d.Decode(new(any)) != io.EOF {
		return errors.New("expected one JSON object")
	}
	return nil
}

func Parse(body []byte, owner, category, id string) (Manifest, error) {
	var m Manifest
	if len(body) > MaxManifest {
		return m, errors.New("manifest exceeds its size limit")
	}
	if err := decode(body, &m); err != nil {
		return m, fmt.Errorf("manifest JSON: %w", err)
	}
	scope, app := "app_exclusive", owner
	if owner == "shared" {
		scope, app = "shared", "*"
	}
	if m.SchemaVersion != 1 || !ID(m.ID) || m.ID != id || !Category(m.Category) || m.Category != category ||
		m.Scope != scope || m.AppID != app {
		return m, errors.New("manifest schema, scope, app_id, category or id does not match its directory")
	}
	if strings.TrimSpace(m.Name) == "" || len(m.Name) > 200 {
		return m, errors.New("manifest.name: must contain 1–200 bytes")
	}
	v, err := config.Version(m.Version)
	if err != nil {
		return m, errors.New("manifest.version must be SemVer")
	}
	m.Version = v.String()
	if m.Platforms == nil {
		m.Platforms = []string{}
	}
	for _, s := range m.Platforms {
		if !config.Platform(s) {
			return m, errors.New("manifest.platforms contains an invalid platform")
		}
	}
	if m.Tags == nil {
		m.Tags = []string{}
	}
	if _, err := config.Version(m.Compatibility.Min); m.Compatibility.Min != "" && err != nil {
		return m, errors.New("compatibility.min_app_version must be SemVer")
	}
	if max, err := config.Version(m.Compatibility.Max); m.Compatibility.Max != "" {
		if err != nil {
			return m, errors.New("compatibility.max_app_version must be SemVer")
		}
		if min, err := config.Version(m.Compatibility.Min); err == nil && min.GreaterThan(max) {
			return m, errors.New("compatibility version range is inverted")
		}
	}
	if err := validatePreview(m.Preview); err != nil {
		return m, err
	}
	m.Artifact.SHA256 = github.SHA256(m.Artifact.SHA256)
	if m.Artifact.SHA256 == "" || m.Artifact.Size <= 0 || m.Artifact.Size >= 1<<53 ||
		!storage.ValidKey(m.Artifact.File) || m.Artifact.GitHubAssetID < 0 ||
		m.Artifact.Storage != "" && !config.ID(m.Artifact.Storage) {
		return m, errors.New("artifact: invalid file, size_bytes, SHA-256 or storage reference")
	}
	if err := validatePayload(m.Category, m.Payload); err != nil {
		return m, err
	}
	return m, nil
}

func validatePreview(p Preview) error {
	if p.Icon == "" && p.IconURL == "" || p.Icon != "" && !lucide.MatchString(p.Icon) {
		return errors.New("preview: provide a Lucide icon or relative icon_url")
	}
	webp := func(s string) bool { return storage.ValidKey(s) && strings.EqualFold(path.Ext(s), ".webp") }
	if p.IconURL != "" && !webp(p.IconURL) && !(storage.ValidKey(p.IconURL) && strings.EqualFold(path.Ext(p.IconURL), ".png")) {
		return errors.New("preview.icon_url must be a relative WebP or PNG file")
	}
	if len(p.Screenshots) > 5 {
		return errors.New("preview.screenshots allows at most 5 WebP images")
	}
	for _, s := range p.Screenshots {
		if !webp(s) {
			return errors.New("preview.screenshots requires relative WebP paths")
		}
	}
	if len(p.Swatches) != 0 && (len(p.Swatches) < 2 || len(p.Swatches) > 6) {
		return errors.New("preview.swatches requires 2–6 colors")
	}
	for _, s := range p.Swatches {
		if !color.MatchString(s) {
			return errors.New("preview.swatches requires hex colors")
		}
	}
	return nil
}

func validatePayload(category string, payload json.RawMessage) error {
	switch category {
	case "theme":
		var value struct {
			Mode   string `json:"mode"`
			Accent string `json:"accent_color"`
			Entry  string `json:"entry_file"`
			Glass  *bool  `json:"supports_glass"`
		}
		if decodePayload(payload, &value) == nil && slices.Contains([]string{"light", "dark", "system"}, value.Mode) &&
			color.MatchString(value.Accent) && storage.ValidKey(value.Entry) && value.Glass != nil {
			return nil
		}
	case "font":
		var value struct {
			Family  string `json:"font_family"`
			Format  string `json:"format"`
			Weights []int  `json:"weights"`
			Subset  string `json:"subset"`
			Text    string `json:"preview_text"`
		}
		if decodePayload(payload, &value) == nil && strings.TrimSpace(value.Family) != "" && len(value.Weights) > 0 &&
			slices.Contains([]string{"ttf", "otf", "woff2"}, value.Format) &&
			slices.Contains([]string{"zh-CN", "zh-TW", "latin", "full"}, value.Subset) && value.Text != "" {
			for _, weight := range value.Weights {
				if weight < 1 || weight > 1000 {
					return errors.New("font payload.weights must be between 1 and 1000")
				}
			}
			return nil
		}
	case "plugin":
		var value struct {
			Runtime     string         `json:"runtime"`
			Entry       string         `json:"entry"`
			Hooks       []string       `json:"hooks"`
			Permissions []any          `json:"permissions"`
			Settings    map[string]any `json:"settings_schema"`
		}
		if decodePayload(payload, &value) == nil && slices.Contains([]string{"js-sandbox", "wasm"}, value.Runtime) &&
			storage.ValidKey(value.Entry) && value.Hooks != nil && value.Permissions != nil {
			return nil
		}
	case "rule":
		var value struct {
			Type   string `json:"preset_type"`
			Engine string `json:"engine"`
			Count  *int   `json:"rule_count"`
			Entry  string `json:"entry_file"`
		}
		if decodePayload(payload, &value) == nil && value.Type != "" && value.Engine != "" &&
			value.Count != nil && *value.Count >= 0 && storage.ValidKey(value.Entry) {
			return nil
		}
	}
	return fmt.Errorf("payload does not match the %s schema", category)
}
