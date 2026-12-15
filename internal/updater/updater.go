// Package updater checks GitHub Releases for newer versions of adbq.
//
// Checking is read-only and strictly opt-out: when disabled in settings no
// network request is ever made. All URLs returned by the GitHub API are
// validated against an HTTPS host allowlist before being surfaced to the UI.
package updater

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	RepoOwner     = "WhileEndless"
	RepoName      = "adbq"
	RepoPageURL   = "https://github.com/WhileEndless/adbq"
	IssuesPageURL = "https://github.com/WhileEndless/adbq/issues"
	ReleasesAPI   = "https://api.github.com/repos/WhileEndless/adbq/releases?per_page=15"
	macAssetName  = "adbq-macos-universal.zip"
	maxBodyBytes  = 1 << 20 // 1 MiB cap on GitHub API response
)

// Release describes one published GitHub release that passed URL/tag validation.
type Release struct {
	Tag         string `json:"tag"`
	Version     string `json:"version"`
	Name        string `json:"name"`
	PageURL     string `json:"pageUrl"`
	Notes       string `json:"notes"`
	PublishedAt string `json:"publishedAt"`
	Prerelease  bool   `json:"prerelease"`
	AssetName   string `json:"assetName,omitempty"`
	AssetURL    string `json:"assetUrl,omitempty"`
	AssetSize   int64  `json:"assetSize,omitempty"`
}

// State is the snapshot surfaced to the UI and menu bar.
type State struct {
	Status         string   `json:"status"` // idle | checking | up-to-date | available | error
	CurrentVersion string   `json:"currentVersion"`
	Latest         *Release `json:"latest,omitempty"`
	CheckedAt      string   `json:"checkedAt,omitempty"`
	Error          string   `json:"error,omitempty"`
	SkippedVersion string   `json:"skippedVersion,omitempty"`
}

// Checker queries GitHub Releases and compares versions against Current.
type Checker struct {
	Current string
	APIURL  string
	Client  *http.Client
}

// NewChecker returns a Checker targeting adbq's official GitHub Releases API.
func NewChecker(currentVersion string) *Checker {
	return &Checker{
		Current: currentVersion,
		APIURL:  ReleasesAPI,
		Client:  &http.Client{Timeout: 12 * time.Second},
	}
}

// Check queries GitHub Releases and returns the newest eligible release.
// Returns (nil, nil) when the current version is already up to date.
func (c *Checker) Check(ctx context.Context, includePrereleases bool) (*Release, error) {
	endpoint := c.APIURL
	if endpoint == "" {
		endpoint = ReleasesAPI
	}
	client := c.Client
	if client == nil {
		client = &http.Client{Timeout: 12 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "adbq/"+strings.TrimPrefix(c.Current, "v"))

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("could not reach GitHub: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests {
		return nil, errors.New("GitHub API rate limit reached — try again later")
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub returned HTTP %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if err != nil {
		return nil, err
	}
	releases, err := ParseReleases(body)
	if err != nil {
		return nil, err
	}
	return PickNewest(c.Current, releases, includePrereleases), nil
}

type ghRelease struct {
	TagName     string    `json:"tag_name"`
	Name        string    `json:"name"`
	HTMLURL     string    `json:"html_url"`
	Body        string    `json:"body"`
	Draft       bool      `json:"draft"`
	Prerelease  bool      `json:"prerelease"`
	PublishedAt string    `json:"published_at"`
	Assets      []ghAsset `json:"assets"`
}

type ghAsset struct {
	Name        string `json:"name"`
	DownloadURL string `json:"browser_download_url"`
	Size        int64  `json:"size"`
}

// ParseReleases decodes a GitHub `/releases` JSON array and filters out drafts,
// malformed tags, and any non-GitHub URLs.
func ParseReleases(data []byte) ([]Release, error) {
	var raw []ghRelease
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("invalid release payload: %w", err)
	}
	out := make([]Release, 0, len(raw))
	for _, r := range raw {
		if r.Draft || !isValidTag(r.TagName) || !IsTrustedPageURL(r.HTMLURL) {
			continue
		}
		rel := Release{
			Tag:         r.TagName,
			Version:     strings.TrimPrefix(strings.TrimPrefix(r.TagName, "v"), "V"),
			Name:        r.Name,
			PageURL:     r.HTMLURL,
			Notes:       strings.TrimSpace(r.Body),
			PublishedAt: r.PublishedAt,
			Prerelease:  r.Prerelease,
		}
		for _, a := range r.Assets {
			if a.Name == macAssetName && isTrustedAssetURL(a.DownloadURL) {
				rel.AssetName = a.Name
				rel.AssetURL = a.DownloadURL
				rel.AssetSize = a.Size
				break
			}
		}
		out = append(out, rel)
	}
	return out, nil
}

// PickNewest selects the highest semver release strictly newer than current.
func PickNewest(current string, releases []Release, includePrereleases bool) *Release {
	var best *Release
	for i := range releases {
		r := releases[i]
		if r.Prerelease && !includePrereleases {
			continue
		}
		if CompareSemver(r.Tag, current) <= 0 {
			continue
		}
		if best == nil || CompareSemver(r.Tag, best.Tag) > 0 {
			cp := r
			best = &cp
		}
	}
	return best
}

// IsTrustedPageURL accepts only HTTPS pages under adbq's GitHub repository.
func IsTrustedPageURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || !strings.EqualFold(u.Host, "github.com") {
		return false
	}
	prefix := "/" + RepoOwner + "/" + RepoName
	return u.Path == prefix || strings.HasPrefix(u.Path, prefix+"/")
}

func isTrustedAssetURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" {
		return false
	}
	host := strings.ToLower(u.Host)
	return host == "github.com" || host == "objects.githubusercontent.com"
}

func isValidTag(tag string) bool {
	if tag == "" || len(tag) > 64 {
		return false
	}
	for i := 0; i < len(tag); i++ {
		ch := tag[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '.' || ch == '-' || ch == '_' {
			continue
		}
		return false
	}
	return true
}

// IsPrerelease reports whether a version literal carries a prerelease suffix
// (e.g. "v0.4.1-beta").
func IsPrerelease(v string) bool {
	_, pre := splitSemver(v)
	return pre != ""
}

// CompareSemver compares two semver tags ("v0.4.1-beta", "0.4.2", "v1.0.0").
// Returns -1 if a < b, 0 if equal, +1 if a > b.
func CompareSemver(a, b string) int {
	ac, ap := splitSemver(a)
	bc, bp := splitSemver(b)
	for i := 0; i < 3; i++ {
		if ac[i] < bc[i] {
			return -1
		}
		if ac[i] > bc[i] {
			return 1
		}
	}
	// Release > prerelease when major.minor.patch match.
	switch {
	case ap == "" && bp == "":
		return 0
	case ap == "":
		return 1
	case bp == "":
		return -1
	default:
		return comparePrerelease(ap, bp)
	}
}

func splitSemver(v string) ([3]int, string) {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(strings.TrimPrefix(v, "v"), "V")
	if idx := strings.IndexByte(v, '+'); idx >= 0 {
		v = v[:idx]
	}
	core, pre, _ := strings.Cut(v, "-")
	parts := strings.Split(core, ".")
	var nums [3]int
	for i := 0; i < 3 && i < len(parts); i++ {
		n, err := strconv.Atoi(parts[i])
		if err == nil && n >= 0 {
			nums[i] = n
		}
	}
	return nums, pre
}

func comparePrerelease(a, b string) int {
	ap := strings.Split(a, ".")
	bp := strings.Split(b, ".")
	for i := 0; i < len(ap) && i < len(bp); i++ {
		if ap[i] == bp[i] {
			continue
		}
		an, aErr := strconv.Atoi(ap[i])
		bn, bErr := strconv.Atoi(bp[i])
		switch {
		case aErr == nil && bErr == nil:
			if an < bn {
				return -1
			}
			return 1
		case aErr == nil:
			return -1
		case bErr == nil:
			return 1
		case ap[i] < bp[i]:
			return -1
		default:
			return 1
		}
	}
	if len(ap) < len(bp) {
		return -1
	}
	if len(ap) > len(bp) {
		return 1
	}
	return 0
}
