package docker

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"time"
)

const (
	maxRepoArchiveBytes   = 100 << 20 // 100 MiB compressed download cap
	maxRepoExtractedBytes = 250 << 20 // 250 MiB unpacked cap
	maxRepoFiles          = 10000
)

type tarballCandidate struct {
	provider string
	url      string
	owner    string
	repo     string
}

func buildTarballCandidates(repoURL, branch string) ([]tarballCandidate, string, string, string, error) {
	u, err := url.Parse(strings.TrimSpace(repoURL))
	if err != nil {
		return nil, "", "", "", fmt.Errorf("invalid repository URL: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, "", "", "", fmt.Errorf("only http/https repository URLs are supported without git CLI")
	}
	host := strings.ToLower(u.Hostname())
	trimmed := strings.Trim(u.Path, "/")
	trimmed = strings.TrimSuffix(trimmed, ".git")
	parts := strings.Split(trimmed, "/")
	if len(parts) < 2 {
		return nil, "", "", "", fmt.Errorf("repository URL must include owner/repo (got %q)", repoURL)
	}
	owner, repo := parts[0], parts[1]
	// Support nested GitLab groups (owner/subgroup/repo)
	fullPath := strings.Join(parts, "/")
	if branch == "" {
		branch = "main"
	}

	var cands []tarballCandidate
	switch {
	case host == "github.com":
		ref := url.PathEscape(branch)
		cands = append(cands,
			tarballCandidate{provider: "github", url: fmt.Sprintf("https://codeload.github.com/%s/%s/tar.gz/refs/heads/%s", owner, repo, ref), owner: owner, repo: repo},
			tarballCandidate{provider: "github", url: fmt.Sprintf("https://codeload.github.com/%s/%s/tar.gz/refs/tags/%s", owner, repo, ref), owner: owner, repo: repo},
		)
	case host == "gitlab.com" || strings.Contains(host, "gitlab"):
		repoName := parts[len(parts)-1]
		ref := url.PathEscape(branch)
		cands = append(cands, tarballCandidate{
			provider: "gitlab",
			url:      fmt.Sprintf("%s://%s/%s/-/archive/%s/%s-%s.tar.gz", u.Scheme, u.Host, fullPath, ref, repoName, ref),
			owner:    owner,
			repo:     repoName,
		})
	case host == "codeberg.org" || strings.Contains(host, "gitea") || strings.Contains(host, "forgejo"):
		ref := url.PathEscape(branch)
		cands = append(cands, tarballCandidate{
			provider: "gitea",
			url:      fmt.Sprintf("%s://%s/%s/archive/%s.tar.gz", u.Scheme, u.Host, fullPath, ref),
			owner:    owner,
			repo:     repo,
		})
	case host == "bitbucket.org":
		ref := url.PathEscape(branch)
		cands = append(cands, tarballCandidate{
			provider: "bitbucket",
			url:      fmt.Sprintf("https://bitbucket.org/%s/%s/get/%s.tar.gz", owner, repo, ref),
			owner:    owner,
			repo:     repo,
		})
	}
	return cands, host, owner, repo, nil
}

func fetchGitHubDefaultBranch(ctx context.Context, httpc *http.Client, owner, repo string) string {
	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, "GET", fmt.Sprintf("https://api.github.com/repos/%s/%s", owner, repo), nil)
	if err != nil {
		return ""
	}
	req.Header.Set("User-Agent", "portix-android/1.0")
	resp, err := httpc.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	var meta struct {
		DefaultBranch string `json:"default_branch"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&meta); err != nil {
		return ""
	}
	return strings.TrimSpace(meta.DefaultBranch)
}

func extractTarGzStripped(r io.Reader, destDir string, onLine func(string)) (int, int64, error) {
	return extractTarGzStrippedContext(context.Background(), r, destDir, onLine)
}

func extractTarGzStrippedContext(ctx context.Context, r io.Reader, destDir string, onLine func(string)) (int, int64, error) {
	if err := os.MkdirAll(destDir, 0755); err != nil {
		return 0, 0, err
	}
	gzr, err := gzip.NewReader(io.LimitReader(r, maxRepoArchiveBytes))
	if err != nil {
		return 0, 0, fmt.Errorf("invalid gzip archive: %w", err)
	}
	defer gzr.Close()

	tr := tar.NewReader(gzr)
	cleanDest := filepath.Clean(destDir)
	files := 0
	var totalBytes int64
	lastReport := 0

	for {
		if err := ctx.Err(); err != nil {
			return files, totalBytes, err
		}
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return files, totalBytes, fmt.Errorf("read tar archive: %w", err)
		}
		// Strip the single top-level directory GitHub/GitLab wrap around archive contents
		name := strings.TrimPrefix(path.Clean("/"+hdr.Name), "/")
		idx := strings.IndexByte(name, '/')
		if idx < 0 {
			continue
		}
		rel := strings.TrimPrefix(name[idx+1:], "/")
		if rel == "" || rel == "." {
			continue
		}
		// Skip pax global headers
		if hdr.Typeflag == tar.TypeXGlobalHeader || hdr.Typeflag == tar.TypeXHeader {
			continue
		}
		target := filepath.Join(cleanDest, filepath.FromSlash(rel))
		if target != cleanDest && !strings.HasPrefix(target, cleanDest+string(os.PathSeparator)) {
			return files, totalBytes, fmt.Errorf("archive contains unsafe path %q", hdr.Name)
		}

		files++
		if files > maxRepoFiles {
			return files, totalBytes, fmt.Errorf("archive exceeds max file count (%d)", maxRepoFiles)
		}

		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0755); err != nil {
				return files, totalBytes, err
			}
		case tar.TypeReg, tar.TypeRegA:
			if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
				return files, totalBytes, err
			}
			f, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, os.FileMode(hdr.Mode)&0777|0600)
			if err != nil {
				return files, totalBytes, err
			}
			n, copyErr := io.Copy(f, io.LimitReader(tr, maxRepoExtractedBytes-totalBytes+1))
			_ = f.Close()
			if copyErr != nil {
				return files, totalBytes, copyErr
			}
			totalBytes += n
			if totalBytes > maxRepoExtractedBytes {
				return files, totalBytes, fmt.Errorf("extracted archive exceeds %d MiB limit", maxRepoExtractedBytes>>20)
			}
		case tar.TypeSymlink:
			// Only keep safe relative symlinks pointing inside the repo root
			if filepath.IsAbs(hdr.Linkname) {
				continue
			}
			resolved := filepath.Clean(filepath.Join(filepath.Dir(target), filepath.FromSlash(hdr.Linkname)))
			if resolved != cleanDest && !strings.HasPrefix(resolved, cleanDest+string(os.PathSeparator)) {
				continue
			}
			if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
				return files, totalBytes, err
			}
			_ = os.Remove(target)
			_ = os.Symlink(hdr.Linkname, target)
		}

		if onLine != nil && files-lastReport >= 100 {
			lastReport = files
			onLine(fmt.Sprintf("→ Extracted %d files (%.1f MB)...", files, float64(totalBytes)/(1024*1024)))
		}
	}
	return files, totalBytes, nil
}

// FetchRepoStream downloads a repository into destDir without requiring an external git binary on Android.
// It uses git CLI if present on Linux/desktop hosts for non-archive URLs, or fast pure-Go HTTPS tarballs on GitHub/GitLab/Codeberg/Bitbucket.
func FetchRepoStream(repoURL, branch, destDir string, onLine func(string)) (string, error) {
	return FetchRepoStreamContext(context.Background(), repoURL, branch, destDir, onLine)
}

// FetchRepoStreamContext is the cancellable variant of FetchRepoStream.
func FetchRepoStreamContext(ctx context.Context, repoURL, branch, destDir string, onLine func(string)) (string, error) {
	emit := func(msg string) {
		if onLine != nil {
			onLine(msg)
		}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	_ = os.RemoveAll(destDir)
	if err := os.MkdirAll(filepath.Dir(destDir), 0755); err != nil {
		return "", err
	}

	httpc := &http.Client{Timeout: 2 * time.Minute}
	cands, host, owner, repo, parseErr := buildTarballCandidates(repoURL, branch)

	// Prefer native git CLI when installed on Linux/VPS (supports private SSH & custom git hosts)
	if gitPath, err := exec.LookPath("git"); err == nil && (len(cands) == 0 || strings.HasPrefix(repoURL, "git@")) {
		emit("→ Using system git (" + gitPath + ")")
		cloneArgs := []string{"clone", "--depth", "1"}
		if branch != "" {
			cloneArgs = append(cloneArgs, "--branch", branch)
		}
		cloneArgs = append(cloneArgs, "--", repoURL, destDir)
		cmd := exec.CommandContext(ctx, gitPath, cloneArgs...)
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
		out, err := cmd.CombinedOutput()
		output := string(out)
		if output != "" {
			for _, ln := range strings.Split(strings.TrimSpace(output), "\n") {
				emit(ln)
			}
		}
		if err != nil {
			return output, fmt.Errorf("git clone failed: %s — %w", strings.TrimSpace(output), err)
		}
		return output, nil
	}

	if parseErr != nil {
		return "", parseErr
	}

	if len(cands) == 0 {
		// Try git CLI if available even for unusual http hosts
		if gitPath, err := exec.LookPath("git"); err == nil {
			cloneArgs := []string{"clone", "--depth", "1"}
			if branch != "" {
				cloneArgs = append(cloneArgs, "--branch", branch)
			}
			cloneArgs = append(cloneArgs, "--", repoURL, destDir)
			cmd := exec.CommandContext(ctx, gitPath, cloneArgs...)
			cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
			out, err := cmd.CombinedOutput()
			return string(out), err
		}
		return "", fmt.Errorf("host %q is not supported by pure-Go archive fetcher yet (supported: GitHub, GitLab, Codeberg/Gitea, Bitbucket) and git is not installed", host)
	}

	var tried []string
	tryCandidate := func(cand tarballCandidate) (bool, string, error) {
		if err := ctx.Err(); err != nil {
			return false, "", err
		}
		tried = append(tried, cand.url)
		emit(fmt.Sprintf("→ Fetching %s archive: %s", cand.provider, cand.url))
		req, err := http.NewRequestWithContext(ctx, "GET", cand.url, nil)
		if err != nil {
			return false, "", err
		}
		req.Header.Set("User-Agent", "portix-android/1.0")
		resp, err := httpc.Do(req)
		if err != nil {
			return false, "", fmt.Errorf("download archive: %w", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusNotFound {
			return false, "", nil
		}
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			return false, "", fmt.Errorf("repository is private or access denied (HTTP %d)", resp.StatusCode)
		}
		if resp.StatusCode != http.StatusOK {
			return false, "", fmt.Errorf("archive download returned HTTP %d", resp.StatusCode)
		}
		if resp.ContentLength > maxRepoArchiveBytes {
			return false, "", fmt.Errorf("archive exceeds %d MiB limit", maxRepoArchiveBytes>>20)
		}
		files, totalBytes, err := extractTarGzStrippedContext(ctx, resp.Body, destDir, emit)
		if err != nil {
			_ = os.RemoveAll(destDir)
			return false, "", err
		}
		summary := fmt.Sprintf("Downloaded %d files (%.2f MB) via %s archive", files, float64(totalBytes)/(1024*1024), cand.provider)
		emit("✓ " + summary)
		return true, summary, nil
	}

	for _, cand := range cands {
		ok, summary, err := tryCandidate(cand)
		if err != nil {
			return "", err
		}
		if ok {
			return summary, nil
		}
	}

	// Smart fallback for GitHub: if requested branch (often default "main") returned 404, query repo's default_branch
	if host == "github.com" {
		if defBranch := fetchGitHubDefaultBranch(ctx, httpc, owner, repo); defBranch != "" && defBranch != branch {
			emit(fmt.Sprintf("→ Branch %q not found — retrying repository default branch %q...", branch, defBranch))
			ref := url.PathEscape(defBranch)
			ok, summary, err := tryCandidate(tarballCandidate{
				provider: "github",
				url:      fmt.Sprintf("https://codeload.github.com/%s/%s/tar.gz/refs/heads/%s", owner, repo, ref),
				owner:    owner,
				repo:     repo,
			})
			if err != nil {
				return "", err
			}
			if ok {
				return summary, nil
			}
		}
	}

	// Final fallback: system git CLI if installed
	if gitPath, err := exec.LookPath("git"); err == nil {
		emit("→ Archive not found — falling back to system git...")
		cloneArgs := []string{"clone", "--depth", "1"}
		if branch != "" {
			cloneArgs = append(cloneArgs, "--branch", branch)
		}
		cloneArgs = append(cloneArgs, "--", repoURL, destDir)
		cmd := exec.CommandContext(ctx, gitPath, cloneArgs...)
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
		out, err := cmd.CombinedOutput()
		if err == nil {
			return string(out), nil
		}
		return string(out), fmt.Errorf("git clone failed: %s — %w", strings.TrimSpace(string(out)), err)
	}

	return "", fmt.Errorf("repository or branch %q not found (tried %s)", branch, strings.Join(tried, ", "))
}
