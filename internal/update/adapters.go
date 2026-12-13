package update

import (
	"encoding/xml"
	"regexp"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

func TauriTarget(value string) string {
	switch strings.ToLower(value) {
	case "darwin", "macos", "osx":
		return "macos"
	case "windows", "win32":
		return "windows"
	case "linux":
		return "linux"
	default:
		return ""
	}
}

func DesktopArch(value string) string {
	switch strings.ToLower(value) {
	case "aarch64", "arm64":
		return "arm64"
	case "armv7", "armv7l", "armhf", "arm":
		return "armv7"
	case "x86_64", "amd64", "x64":
		return "x64"
	case "i686", "i386", "ia32", "x86":
		return "x86"
	case "universal":
		return "universal"
	default:
		return ""
	}
}

func ElectronPlatform(filename string) string {
	switch filename {
	case "latest.yml", "beta.yml":
		return "windows"
	case "latest-mac.yml", "beta-mac.yml":
		return "macos"
	case "latest-linux.yml", "beta-linux.yml":
		return "linux"
	default:
		return ""
	}
}

type TauriFeed struct {
	Version   string `json:"version"`
	Notes     string `json:"notes"`
	Date      string `json:"pub_date"`
	URL       string `json:"url"`
	Signature string `json:"signature"`
}

func Tauri(r Result) TauriFeed {
	return TauriFeed{Version: r.Latest, Notes: r.Changelog, Date: r.Published.UTC().Format(time.RFC3339),
		URL: r.Asset.URL, Signature: r.Asset.Signature}
}

type electronFile struct {
	URL    string `yaml:"url"`
	SHA512 string `yaml:"sha512"`
	Size   int64  `yaml:"size"`
}

func Electron(r Result) ([]byte, error) {
	return yaml.Marshal(struct {
		Version     string         `yaml:"version"`
		Files       []electronFile `yaml:"files"`
		Path        string         `yaml:"path"`
		SHA512      string         `yaml:"sha512"`
		ReleaseDate string         `yaml:"releaseDate"`
		Notes       string         `yaml:"releaseNotes"`
	}{r.Latest, []electronFile{{r.Asset.URL, r.Asset.SHA512, r.Asset.Size}}, r.Asset.URL, r.Asset.SHA512,
		r.Published.UTC().Format(time.RFC3339), r.Changelog})
}

type rss struct {
	XMLName   xml.Name `xml:"rss"`
	Version   string   `xml:"version,attr"`
	Namespace string   `xml:"xmlns:sparkle,attr"`
	Channel   channel  `xml:"channel"`
}

type channel struct {
	Title string `xml:"title"`
	Items []item `xml:"item"`
}

type item struct {
	Title        string    `xml:"title"`
	Version      string    `xml:"sparkle:version"`
	ShortVersion string    `xml:"sparkle:shortVersionString"`
	Published    string    `xml:"pubDate"`
	Description  string    `xml:"description"`
	File         enclosure `xml:"enclosure"`
}

type enclosure struct {
	URL       string `xml:"url,attr"`
	Length    int64  `xml:"length,attr"`
	MIME      string `xml:"type,attr"`
	Signature string `xml:"sparkle:edSignature,attr"`
}

var sparkleSignature = regexp.MustCompile(`(?:sparkle:)?edSignature="([^"]+)"`)

func Sparkle(app string, r Result) ([]byte, error) {
	feed := rss{Version: "2.0", Namespace: "http://www.andymatuschak.org/xml-namespaces/sparkle", Channel: channel{Title: app}}
	if r.Asset != nil {
		signature := r.Asset.Signature
		if match := sparkleSignature.FindStringSubmatch(signature); len(match) == 2 {
			signature = match[1]
		}
		feed.Channel.Items = []item{{
			Title: r.Latest, Version: strings.SplitN(r.Latest, "-", 2)[0], ShortVersion: r.Latest,
			Published: r.Published.UTC().Format(time.RFC1123Z), Description: r.Changelog,
			File: enclosure{r.Asset.URL, r.Asset.Size, "application/octet-stream", signature},
		}}
	}
	body, err := xml.MarshalIndent(feed, "", "  ")
	return append([]byte(xml.Header), body...), err
}
