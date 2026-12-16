package github

import (
	"strings"
	"testing"
)

func TestAssetAndChecksums(t *testing.T) {
	for _, c := range []struct{ name, platform, arch string }{
		{"release-arm64-v8a.apk", "android", "arm64"},
		{"nora-music-1.2.3-armeabi-v7a.apk", "android", "armv7"},
		{"app-linux-armv7l.AppImage", "linux", "armv7"},
		{"App-x86-setup.exe", "windows", "x86"},
		{"App-x64-universal.dmg", "macos", "universal"},
		{"App-win64.exe", "windows", "x64"},
		{"app-linux-x86_64.AppImage", "linux", "x64"},
		{"app-x86_64.AppImage.tar.gz", "linux", "x64"},
		{"App-1.2.0-arm64-mac.zip", "macos", "arm64"},
		{"app.ipa", "ios", "universal"},
		{"App.exe.sha256", "", "universal"},
		{"SHA256SUMS.txt", "", "universal"},
		{"latest-linux.yml", "", "universal"},
		{"product-darwin-aarch64.app.tar.gz", "macos", "arm64"},
	} {
		got, ok := ParseAsset(c.name, nil)
		if ok != (c.platform != "") || got.Platform != c.platform || got.Arch != c.arch {
			t.Errorf("%s: %+v", c.name, got)
		}
	}
	digest := strings.Repeat("a", 64)
	list := ChecksumList([]byte(digest + " *file with space.exe\nSHA256 (Another.apk) = " + digest))
	if list["file with space.exe"] != digest || list["Another.apk"] != digest || SingleChecksum([]byte(digest+"\n")) != digest {
		t.Fatalf("wrong checksum map: %v", list)
	}
}
