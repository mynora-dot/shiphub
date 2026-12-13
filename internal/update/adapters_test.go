package update

import (
	"encoding/xml"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

func TestDesktopFeedFormats(t *testing.T) {
	r := Result{Latest: "1.2.0", Published: time.Unix(10, 0), Changelog: "<hello>",
		Asset: &Asset{URL: "https://shiphub.example/api/v1/dl/token", Size: 47, SHA512: "a-checksum",
			Signature: `sparkle:edSignature="test-value" length="47"`}}
	if feed := Tauri(r); feed.Version != "1.2.0" || feed.Date != "1970-01-01T00:00:10Z" {
		t.Fatalf("unexpected Tauri feed: %+v", feed)
	}
	content, err := Electron(r)
	var electron struct {
		Files []electronFile `yaml:"files"`
	}
	if err != nil || yaml.Unmarshal(content, &electron) != nil || len(electron.Files) != 1 || electron.Files[0].SHA512 != r.Asset.SHA512 {
		t.Fatalf("unexpected Electron feed: %s (%v)", content, err)
	}
	content, err = Sparkle("name", r)
	if err != nil || !strings.Contains(string(content), `sparkle:edSignature="test-value"`) ||
		!strings.Contains(string(content), "&lt;hello&gt;") || xml.Unmarshal(content, new(rss)) != nil {
		t.Fatalf("unexpected Sparkle feed: %s (%v)", content, err)
	}
}
