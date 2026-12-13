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
		{`"app_id":"music-hub"`, `"app_id":"another"`}, {"package.zip", "../package.zip"},
		{"moon-star", ""}, {"#ffffff", "red"}, {strings.Repeat("a", 64), "short"},
		{`"supports_glass":true`, `"arbitrary":true`}, {"2.0.0", "1.0.0"},
	} {
		changed := strings.Replace(raw, modification[0], modification[1], 1)
		if _, err := Parse([]byte(changed), "music-hub", "theme", "night"); err == nil {
			t.Errorf("accepted invalid modification %s", modification[1])
		}
	}
}
