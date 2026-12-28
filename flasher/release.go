package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	defaultRepoAPI  = "https://api.github.com/repos/hashir-one/portix-os/releases/latest"
	flasherVersion  = "1.0.3"
)

// ReleaseAsset describes one file attached to a GitHub release.
type ReleaseAsset struct {
	Name               string `json:"name"`
	Size               int64  `json:"size"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

// ReleaseInfo summarizes a GitHub release.
type ReleaseInfo struct {
	TagName     string         `json:"tag_name"`
	Name        string         `json:"name"`
	HTMLURL     string         `json:"html_url"`
	PublishedAt string         `json:"published_at"`
	Assets      []ReleaseAsset `json:"assets"`
	TWRPAsset   *ReleaseAsset  `json:"twrp_asset,omitempty"`
	SumsAsset   *ReleaseAsset  `json:"sums_asset,omitempty"`
}

var releaseAPIURL = defaultRepoAPI

// FetchLatestRelease queries GitHub Releases for the latest PortixOS build.
func FetchLatestRelease() (*ReleaseInfo, error) {
	client := &http.Client{Timeout: 15 * time.Second}
	req, err := http.NewRequest("GET", releaseAPIURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "portix-flasher/"+flasherVersion)
	req.Header.Set("Accept", "application/vnd.github+json")

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to reach GitHub Releases: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub API returned HTTP %d", resp.StatusCode)
	}

	var rel ReleaseInfo
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		return nil, fmt.Errorf("invalid GitHub release JSON: %w", err)
	}
	rel.TWRPAsset = SelectTWRPAsset(rel.Assets)
	for i := range rel.Assets {
		if strings.EqualFold(rel.Assets[i].Name, "SHA256SUMS.txt") {
			rel.SumsAsset = &rel.Assets[i]
			break
		}
	}
	return &rel, nil
}

// SelectTWRPAsset picks the TWRP flashable ZIP for SM-G570F (on5xelte).
func SelectTWRPAsset(assets []ReleaseAsset) *ReleaseAsset {
	for i := range assets {
		low := strings.ToLower(assets[i].Name)
		if strings.Contains(low, "on5xelte") && strings.HasSuffix(low, "-twrp.zip") {
			return &assets[i]
		}
	}
	for i := range assets {
		low := strings.ToLower(assets[i].Name)
		if strings.HasPrefix(low, "portix-os-") && strings.HasSuffix(low, ".zip") {
			return &assets[i]
		}
	}
	return nil
}

// ParseSHA256Sums parses standard sha256sum output lines ("<hex>  <filename>" or "*<filename>").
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
		name := strings.TrimPrefix(fields[len(fields)-1], "*")
		name = filepath.Base(name)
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
	req.Header.Set("User-Agent", "portix-flasher/"+flasherVersion)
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

// VerifyFileSHA256 computes SHA-256 of path and compares against expected (case-insensitive).
func VerifyFileSHA256(path, expected string) (string, bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", false, err
	}
	defer f.Close()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", false, err
	}
	got := hex.EncodeToString(h.Sum(nil))
	if expected == "" {
		return got, true, nil
	}
	return got, strings.EqualFold(got, strings.TrimSpace(expected)), nil
}

// DownloadAndVerify streams url to a temp file, hashes on the fly, verifies SHA-256,
// and atomically moves it to dest only when verification passes.
func DownloadAndVerify(url, dest, expectedSHA string, progress func(done, total int64)) (string, error) {
	if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
		return "", err
	}
	client := &http.Client{Timeout: 20 * time.Minute}
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "portix-flasher/"+flasherVersion)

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
			if progress != nil && (time.Since(lastReport) > 200*time.Millisecond || rerr == io.EOF) {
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
	if expectedSHA != "" && !strings.EqualFold(got, strings.TrimSpace(expectedSHA)) {
		return got, fmt.Errorf("SHA-256 mismatch: expected %s, got %s", expectedSHA, got)
	}
	if err := os.Rename(tmpName, dest); err != nil {
		return got, err
	}
	cleanup = false
	return got, nil
}
