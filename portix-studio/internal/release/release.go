package release

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

const UserAgent = "PortixStudio/1.0"

// ReleaseAsset describes one downloadable asset attached to a GitHub release.
type ReleaseAsset struct {
	Name               string `json:"name"`
	Size               int64  `json:"size"`
	BrowserDownloadURL string `json:"browser_download_url"`
	Cached             bool   `json:"cached,omitempty"`
	CachedPath         string `json:"cached_path,omitempty"`
}

// ReleaseInfo summarizes a GitHub release with matched device assets.
type ReleaseInfo struct {
	TagName       string         `json:"tag_name"`
	Name          string         `json:"name"`
	HTMLURL       string         `json:"html_url"`
	PublishedAt   string         `json:"published_at"`
	Prerelease    bool           `json:"prerelease"`
	Draft         bool           `json:"draft"`
	Assets        []ReleaseAsset `json:"assets"`
	SumsAsset     *ReleaseAsset  `json:"sums_asset,omitempty"`
	MatchedAsset  *ReleaseAsset  `json:"matched_asset,omitempty"`
	PortableAsset *ReleaseAsset  `json:"portable_asset,omitempty"`
}

// CacheRoot returns %LOCALAPPDATA%\PortixStudio\downloads (or XDG equivalent).
func CacheRoot() string {
	if lad := os.Getenv("LOCALAPPDATA"); lad != "" {
		return filepath.Join(lad, "PortixStudio", "downloads")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".cache", "PortixStudio", "downloads")
	}
	return filepath.Join(os.TempDir(), "PortixStudio", "downloads")
}

// AssetCachePath computes the deterministic local cache path for repo/tag/asset.
func AssetCachePath(repo, tag, name string) string {
	safeRepo := strings.ReplaceAll(repo, "/", "_")
	safeTag := filepath.Base(strings.TrimSpace(tag))
	safeName := filepath.Base(strings.TrimSpace(name))
	return filepath.Join(CacheRoot(), safeRepo, safeTag, safeName)
}

var githubAPIBase = "https://api.github.com"

// FetchReleases lists up to 20 recent non-draft releases from owner/repo.
func FetchReleases(repo string) ([]ReleaseInfo, error) {
	if strings.TrimSpace(repo) == "" {
		repo = "hashir-one/portix-os"
	}
	url := fmt.Sprintf("%s/repos/%s/releases?per_page=20", githubAPIBase, repo)
	client := &http.Client{Timeout: 15 * time.Second}
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", UserAgent)
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to reach GitHub Releases: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub API returned HTTP %d for %s", resp.StatusCode, repo)
	}
	var all []ReleaseInfo
	if err := json.NewDecoder(resp.Body).Decode(&all); err != nil {
		return nil, fmt.Errorf("invalid GitHub release JSON: %w", err)
	}
	out := make([]ReleaseInfo, 0, len(all))
	for _, r := range all {
		if r.Draft {
			continue
		}
		for i := range r.Assets {
			cp := AssetCachePath(repo, r.TagName, r.Assets[i].Name)
			if st, err := os.Stat(cp); err == nil && !st.IsDir() && (r.Assets[i].Size == 0 || st.Size() == r.Assets[i].Size) {
				r.Assets[i].Cached = true
				r.Assets[i].CachedPath = cp
			}
			if strings.EqualFold(r.Assets[i].Name, "SHA256SUMS.txt") {
				a := r.Assets[i]
				r.SumsAsset = &a
			}
		}
		out = append(out, r)
	}
	return out, nil
}

// MatchTagPrefix checks if tag matches any allowed prefix (empty list matches all).
func MatchTagPrefix(tag string, prefixes []string) bool {
	if len(prefixes) == 0 {
		return true
	}
	for _, p := range prefixes {
		if p != "" && strings.HasPrefix(tag, p) {
			return true
		}
	}
	return false
}

// MatchAssetGlob matches an asset filename case-insensitively against a glob (e.g. "*on5xelte*-twrp.zip").
func MatchAssetGlob(name, glob string) bool {
	if strings.TrimSpace(glob) == "" {
		return false
	}
	ok, err := path.Match(strings.ToLower(glob), strings.ToLower(name))
	return err == nil && ok
}

// FilterForProfile returns all matching releases for tagPrefixes with MatchedAsset/PortableAsset populated.
func FilterForProfile(releases []ReleaseInfo, tagPrefixes []string, assetGlob, portableGlob string) []ReleaseInfo {
	out := make([]ReleaseInfo, 0)
	for i := range releases {
		r := releases[i]
		if !MatchTagPrefix(r.TagName, tagPrefixes) {
			continue
		}
		r.MatchedAsset = nil
		r.PortableAsset = nil
		for j := range r.Assets {
			if assetGlob != "" && r.MatchedAsset == nil && MatchAssetGlob(r.Assets[j].Name, assetGlob) {
				a := r.Assets[j]
				r.MatchedAsset = &a
			}
			if portableGlob != "" && r.PortableAsset == nil && MatchAssetGlob(r.Assets[j].Name, portableGlob) {
				a := r.Assets[j]
				r.PortableAsset = &a
			}
		}
		if r.MatchedAsset != nil || r.PortableAsset != nil {
			out = append(out, r)
		}
	}
	return out
}

// SelectLatestForProfile returns the newest release containing an asset matching assetGlob or portableGlob.
func SelectLatestForProfile(releases []ReleaseInfo, tagPrefixes []string, assetGlob, portableGlob string) *ReleaseInfo {
	matches := FilterForProfile(releases, tagPrefixes, assetGlob, portableGlob)
	if len(matches) == 0 {
		return nil
	}
	return &matches[0]
}

// ParseSHA256Sums parses standard sha256sum output ("<64-hex>  <filename>" or "*<filename>").
func ParseSHA256Sums(content string) map[string]string {
	out := make(map[string]string)
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		sum := strings.ToLower(fields[0])
		if len(sum) != 64 {
			continue
		}
		name := filepath.Base(strings.TrimPrefix(fields[len(fields)-1], "*"))
		out[name] = sum
	}
	return out
}

// FetchSHA256Sums downloads and parses SHA256SUMS.txt.
func FetchSHA256Sums(sumsURL string) (map[string]string, error) {
	client := &http.Client{Timeout: 15 * time.Second}
	req, err := http.NewRequest("GET", sumsURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", UserAgent)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("failed to download SHA256SUMS.txt: HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	return ParseSHA256Sums(string(data)), nil
}

// VerifyFileSHA256 computes SHA-256 of path and compares against expected (if non-empty).
func VerifyFileSHA256(fpath, expected string) (string, bool, error) {
	f, err := os.Open(fpath)
	if err != nil {
		return "", false, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", false, err
	}
	got := hex.EncodeToString(h.Sum(nil))
	if strings.TrimSpace(expected) == "" {
		return got, true, nil
	}
	return got, strings.EqualFold(got, strings.TrimSpace(expected)), nil
}

// DownloadAndVerify streams url to a temp file, hashes on the fly, verifies SHA-256, and renames atomically.
func DownloadAndVerify(url, referer, dest, expectedSHA string, progress func(done, total int64)) (string, error) {
	if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
		return "", err
	}
	client := &http.Client{Timeout: 25 * time.Minute}
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", UserAgent)
	if referer != "" {
		req.Header.Set("Referer", referer)
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download failed: HTTP %d", resp.StatusCode)
	}

	tmp, err := os.CreateTemp(filepath.Dir(dest), ".portix-dl-*")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	h := sha256.New()
	buf := make([]byte, 256*1024)
	var done int64
	total := resp.ContentLength
	lastReport := time.Time{}

	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := tmp.Write(buf[:n]); werr != nil {
				_ = tmp.Close()
				return "", werr
			}
			_, _ = h.Write(buf[:n])
			done += int64(n)
			if progress != nil && (time.Since(lastReport) > 150*time.Millisecond || rerr == io.EOF) {
				progress(done, total)
				lastReport = time.Now()
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			_ = tmp.Close()
			return "", rerr
		}
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	got := hex.EncodeToString(h.Sum(nil))
	if strings.TrimSpace(expectedSHA) != "" && !strings.EqualFold(got, strings.TrimSpace(expectedSHA)) {
		return got, fmt.Errorf("SHA-256 mismatch: expected %s, got %s", expectedSHA, got)
	}
	if err := os.Rename(tmpName, dest); err != nil {
		_ = os.Remove(dest)
		if err2 := os.Rename(tmpName, dest); err2 != nil {
			return got, err2
		}
	}
	cleanup = false
	return got, nil
}
