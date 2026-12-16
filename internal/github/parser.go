package github

import (
	"bufio"
	"bytes"
	"encoding/hex"
	"path"
	"regexp"
	"strings"

	"shiphub/internal/config"
)

var (
	windowsName = regexp.MustCompile(`(?:^|[-_. ])win(?:dows|32|64)?(?:[-_. ]|$)`)
	macName     = regexp.MustCompile(`(?:^|[-_. ])mac(?:[-_. ]|$)`)
	x86Name     = regexp.MustCompile(`(?:^|[-_. ])x86(?:[-_. ]|$)`)
	hexDigest   = regexp.MustCompile(`(?i)^[a-f0-9]{64}$`)
)

type PlatformAsset struct {
	Platform string
	Arch     string
	Format   string
}

func Sidecar(name string) bool {
	n := strings.ToLower(name)
	ext := path.Ext(n)
	return strings.HasPrefix(n, "sha256sums") ||
		(strings.HasPrefix(n, "latest") && (ext == ".yml" || ext == ".yaml")) ||
		ext == ".sha256" || ext == ".sha512" || ext == ".sig" || ext == ".asc" || ext == ".blockmap"
}

func ParseAsset(name string, overrides []config.MatchRule) (PlatformAsset, bool) {
	n := strings.ToLower(name)
	out := PlatformAsset{Arch: "universal", Format: strings.TrimPrefix(path.Ext(n), ".")}
	if Sidecar(n) {
		return out, false
	}
	for _, rule := range overrides {
		if re, err := regexp.Compile(rule.Regex); err == nil && re.MatchString(name) {
			out.Platform, out.Arch = rule.Platform, rule.Arch
			return out, true
		}
	}
	switch out.Format {
	case "apk", "aab":
		out.Platform = "android"
	case "ipa":
		out.Platform = "ios"
	case "dmg", "pkg":
		out.Platform = "macos"
	case "exe", "msi", "msix":
		out.Platform = "windows"
	case "appimage", "deb", "rpm":
		out.Platform = "linux"
	default:
		switch {
		case hasAny(n, "macos", "darwin", "osx", ".app.tar.") || macName.MatchString(n):
			out.Platform = "macos"
		case windowsName.MatchString(n):
			out.Platform = "windows"
		case strings.Contains(n, "linux") || strings.HasSuffix(n, ".appimage.tar.gz"):
			out.Platform = "linux"
		}
	}
	switch {
	case strings.Contains(n, "universal"):
	case hasAny(n, "arm64", "aarch64", "apple-silicon"):
		out.Arch = "arm64"
	case hasAny(n, "x86_64", "amd64", "x64", "win64"):
		out.Arch = "x64"
	case hasAny(n, "armeabi-v7a", "armv7", "armhf"):
		out.Arch = "armv7"
	case hasAny(n, "i386", "ia32", "win32") || x86Name.MatchString(n):
		out.Arch = "x86"
	}
	return out, out.Platform != ""
}

func hasAny(s string, needles ...string) bool {
	for _, n := range needles {
		if strings.Contains(s, n) {
			return true
		}
	}
	return false
}

func SHA256(value string) string {
	if !hexDigest.MatchString(value) {
		return ""
	}
	return strings.ToLower(value)
}

func ChecksumList(body []byte) map[string]string {
	out := make(map[string]string)
	s := bufio.NewScanner(bytes.NewReader(body))
	for s.Scan() {
		line := strings.TrimSpace(s.Text())
		// shasum and GNU binary-mode format, including spaces in filenames.
		fields := strings.Fields(line)
		if len(fields) >= 2 {
			if digest := SHA256(fields[0]); digest != "" {
				name := strings.TrimPrefix(strings.TrimSpace(line[len(fields[0]):]), "*")
				out[strings.TrimPrefix(name, "./")] = digest
				continue
			}
		}
		if name, value, ok := strings.Cut(strings.TrimPrefix(line, "SHA256 ("), ") = "); ok {
			if digest := SHA256(value); digest != "" {
				out[name] = digest
			}
		}
	}
	return out
}

func SingleChecksum(body []byte) string {
	fields := strings.Fields(string(body))
	if len(fields) == 0 {
		return ""
	}
	return SHA256(fields[0])
}

func DecodeHex(s string, size int) ([]byte, bool) {
	if len(s) != size*2 {
		return nil, false
	}
	data, err := hex.DecodeString(s)
	return data, err == nil
}
