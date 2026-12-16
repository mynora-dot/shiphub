package store

import (
	"strings"
	"testing"

	"shiphub/internal/config"
)

func TestManifestSchemaAndCompatibility(t *testing.T) {
	raw := `{
		"schema_version":1, "id":"night", "app_id":"music-hub","scope":"app_exclusive",
		"category":"theme","name":"Night","version":"1.1.0","platforms":["android"],
		"compatibility":{"min_app_version":"1.2.0","max_app_version":"2.0.0"},
		"preview":{"icon":"moon-star","swatches":["#000000","#ffffff"]},
		"payload":{"mode":"dark","accent_color":"#123456","entry_file":"theme.json","supports_glass":true},
		"artifact":{"file":"package.zip","size_bytes":1290,"sha256":"` + strings.Repeat("a", 64) + `"}
	}`
	m, err := Parse([]byte(raw), "music-hub", "theme", "night")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"github_asset_id", "github_release_asset_id"} {
		withRelease := strings.Replace(raw, `"size_bytes":1290`, `"size_bytes":1290,"`+name+`":42`, 1)
		got, e := Parse([]byte(withRelease), "music-hub", "theme", "night")
		if e != nil || got.Artifact.GitHubAssetID != 42 {
			t.Fatalf("%s did not select asset 42: %v", name, e)
		}
	}
	for _, row := range []struct {
		version, platform string
		want              bool
	}{
		{"1.1.9", "android", false},
		{"1.2.0", "android", true},
		{"2.0.0", "android", true},
		{"2.0.1", "android", false},
		{"1.5.0", "ios", false},
	} {
		v, _ := config.Version(row.version)
		if Compatible(m, row.platform, v) != row.want {
			t.Errorf("compatibility for %+v", row)
		}
	}
	for _, modification := range [][2]string{
		{`"size_bytes":1290`, `"size_bytes":1290,"github_asset_id":41,"github_release_asset_id":42`},
		{`"size_bytes":1290`, `"size_bytes":1290,"wrong_field":1`},
		{`"app_id":"music-hub"`, `"app_id":"another"`}, {"package.zip", "../package.zip"},
		{"moon-star", ""}, {"#ffffff", "red"}, {strings.Repeat("a", 64), "short"},
		{`"supports_glass":true`, `"arbitrary":true`}, {"2.0.0", "1.0.0"},
	} {
		changed := strings.Replace(raw, modification[0], modification[1], 1)
		if _, err := Parse([]byte(changed), "music-hub", "theme", "night"); err == nil {
			t.Errorf("accepted invalid modification %s", modification[1])
		}
	}

	pluginRaw := `{
		"schema_version":1, "id":"com.noramusic.catalog.kg", "app_id":"noramusic-desktop","scope":"app_exclusive",
		"category":"plugin","name":"酷狗音乐曲库","version":"0.0.1","platforms":["windows","macos","linux"],
		"tags":["catalog"],"compatibility":{"min_app_version":"0.0.1","max_app_version":null},
		"preview":{"icon":"disc-3"},
		"payload":{"runtime":"js-sandbox","entry":"index.js","hooks":["music_catalog"],
			"permissions":[{"key":"api","name":"net.https","required":true,"origins":["https://songsearch.kugou.com"]}],
			"kind":"catalog","publisher":"com.noramusic","icon_svg":"data:image/svg+xml;base64,PHN2Zz48L3N2Zz4="},
		"artifact":{"file":"com.noramusic.catalog.kg-0.0.1.nmp","size_bytes":60097,"sha256":"` + strings.Repeat("b", 64) + `"}
	}`
	if _, err := Parse([]byte(pluginRaw), "noramusic-desktop", "plugin", "com.noramusic.catalog.kg"); err != nil {
		t.Fatalf("plugin manifest with structured permissions and extra payload fields rejected: %v", err)
	}
}
