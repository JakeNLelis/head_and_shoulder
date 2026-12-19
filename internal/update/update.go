// Package update implements SHA-256 verified self-updates for the hs binary
// from official GitHub Releases across Linux, macOS, and Windows.
package update

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultAPIBase is the GitHub Releases API endpoint for this repository.
	DefaultAPIBase = "https://api.github.com/repos/JakeNLelis/head_and_shoulder/releases"
	// MaxArchiveBytes caps downloaded release archives to prevent runaway downloads.
	MaxArchiveBytes = 64 << 20
)

// Options configures a check or self-update run.
type Options struct {
	CurrentVersion string
	TargetTag      string // optional exact tag (e.g. "v0.1.2"); empty = latest release
	CheckOnly      bool
	Force          bool
	GOOS           string       // defaults to runtime.GOOS
	GOARCH         string       // defaults to runtime.GOARCH
	ExecutablePath string       // defaults to os.Executable()
	APIBase        string       // defaults to DefaultAPIBase
	HTTPClient     *http.Client // defaults to a 60s timeout client
}

// Result reports the outcome of Check / Apply.
type Result struct {
	CurrentVersion string
	LatestVersion  string
	ReleaseURL     string
	AssetName      string
	ExecutablePath string
	UpToDate       bool
	Updated        bool
}

type ghRelease struct {
	TagName string    `json:"tag_name"`
	HTMLURL string    `json:"html_url"`
	Assets  []ghAsset `json:"assets"`
}

type ghAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

// CleanupOldBinary removes any leftover `.old` executable left behind by a
// previous Windows in-place update. Safe to call on every startup.
func CleanupOldBinary() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	_ = os.Remove(exe + ".old")
}

// Apply checks GitHub Releases for a newer version of hs and, unless CheckOnly
// is set or already up to date, downloads the platform archive, verifies its
// SHA-256 hash against checksums.txt, and atomically replaces the executable.
func Apply(ctx context.Context, opt Options) (Result, error) {
	goos := opt.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	goarch := opt.GOARCH
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	apiBase := strings.TrimRight(opt.APIBase, "/")
	if apiBase == "" {
		apiBase = DefaultAPIBase
	}
	client := opt.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 60 * time.Second}
	}

	relURL := apiBase + "/latest"
	if tag := strings.TrimSpace(opt.TargetTag); tag != "" {
		if !strings.HasPrefix(tag, "v") {
			tag = "v" + tag
		}
		relURL = apiBase + "/tags/" + tag
	}

	rel, err := fetchRelease(ctx, client, relURL)
	if err != nil {
		return Result{}, err
	}

	res := Result{
		CurrentVersion: opt.CurrentVersion,
		LatestVersion:  rel.TagName,
		ReleaseURL:     rel.HTMLURL,
	}

	if !opt.Force && CompareVersions(opt.CurrentVersion, rel.TagName) >= 0 {
		res.UpToDate = true
		return res, nil
	}

	assetName, binName, err := AssetNameFor(rel.TagName, goos, goarch)
	if err != nil {
		return res, err
	}
	res.AssetName = assetName

	if opt.CheckOnly {
		return res, nil
	}

	archiveAsset := findAsset(rel.Assets, assetName)
	if archiveAsset == nil {
		return res, fmt.Errorf("release %s does not include asset %s", rel.TagName, assetName)
	}
	checksumsAsset := findAsset(rel.Assets, "checksums.txt")
	if checksumsAsset == nil {
		return res, fmt.Errorf("release %s is missing checksums.txt; refusing unverified update", rel.TagName)
	}

	checksumsRaw, err := downloadBytes(ctx, client, checksumsAsset.BrowserDownloadURL, 1<<20)
	if err != nil {
		return res, fmt.Errorf("download checksums.txt: %w", err)
	}
	wantHash, err := LookupChecksum(string(checksumsRaw), assetName)
	if err != nil {
		return res, err
	}

	archiveBytes, err := downloadBytes(ctx, client, archiveAsset.BrowserDownloadURL, MaxArchiveBytes)
	if err != nil {
		return res, fmt.Errorf("download %s: %w", assetName, err)
	}
	sum := sha256.Sum256(archiveBytes)
	gotHash := hex.EncodeToString(sum[:])
	if !strings.EqualFold(gotHash, wantHash) {
		return res, fmt.Errorf("SHA-256 mismatch for %s: got %s, want %s (update aborted)", assetName, gotHash, wantHash)
	}

	var binData []byte
	if strings.HasSuffix(assetName, ".zip") {
		binData, err = extractFromZip(archiveBytes, binName)
	} else {
		binData, err = extractFromTarGz(archiveBytes, binName)
	}
	if err != nil {
		return res, fmt.Errorf("extract %s from %s: %w", binName, assetName, err)
	}

	exePath := opt.ExecutablePath
	if exePath == "" {
		exePath, err = os.Executable()
		if err != nil {
			return res, fmt.Errorf("locate current executable: %w", err)
		}
		if resolved, err := filepath.EvalSymlinks(exePath); err == nil {
			exePath = resolved
		}
	}
	res.ExecutablePath = exePath

	if err := replaceExecutable(exePath, binData, goos); err != nil {
		if errors.Is(err, os.ErrPermission) {
			return res, fmt.Errorf("permission denied replacing %s — re-run with elevated permissions or run: go install github.com/JakeNLelis/head_and_shoulder/cmd/hs@%s", exePath, rel.TagName)
		}
		return res, err
	}
	res.Updated = true
	return res, nil
}

// AssetNameFor returns the GoReleaser archive filename and inner binary name
// for the given version tag, OS, and architecture.
func AssetNameFor(tag, goos, goarch string) (archiveName, binaryName string, err error) {
	ver := strings.TrimPrefix(strings.TrimSpace(tag), "v")
	if ver == "" {
		return "", "", fmt.Errorf("empty release tag")
	}
	switch goos + "/" + goarch {
	case "linux/amd64", "linux/arm64", "darwin/amd64", "darwin/arm64":
		return fmt.Sprintf("head_and_shoulder_%s_%s_%s.tar.gz", ver, goos, goarch), "hs", nil
	case "windows/amd64":
		return fmt.Sprintf("head_and_shoulder_%s_windows_amd64.zip", ver), "hs.exe", nil
	default:
		return "", "", fmt.Errorf("no prebuilt binary for %s/%s — update with: go install github.com/JakeNLelis/head_and_shoulder/cmd/hs@%s", goos, goarch, tag)
	}
}

// CompareVersions compares two semver tags (e.g. "v0.1.1" vs "v0.1.2").
// Returns -1 if a < b, 0 if equal, +1 if a > b. Non-semver versions such as
// "dev" are treated as older than any tagged release.
func CompareVersions(a, b string) int {
	pa, oka := parseSemver(a)
	pb, okb := parseSemver(b)
	if !oka && !okb {
		return strings.Compare(a, b)
	}
	if !oka {
		return -1
	}
	if !okb {
		return 1
	}
	for i := 0; i < 3; i++ {
		if pa.nums[i] < pb.nums[i] {
			return -1
		}
		if pa.nums[i] > pb.nums[i] {
			return 1
		}
	}
	// Release > prerelease when major.minor.patch match.
	if pa.pre == "" && pb.pre != "" {
		return 1
	}
	if pa.pre != "" && pb.pre == "" {
		return -1
	}
	return strings.Compare(pa.pre, pb.pre)
}

type semver struct {
	nums [3]int
	pre  string
}

func parseSemver(raw string) (semver, bool) {
	s := strings.TrimPrefix(strings.TrimSpace(raw), "v")
	if s == "" {
		return semver{}, false
	}
	if idx := strings.IndexByte(s, '+'); idx >= 0 {
		s = s[:idx]
	}
	var pre string
	if idx := strings.IndexByte(s, '-'); idx >= 0 {
		pre = s[idx+1:]
		s = s[:idx]
	}
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return semver{}, false
	}
	var out semver
	out.pre = pre
	for i := 0; i < 3; i++ {
		n, err := strconv.Atoi(parts[i])
		if err != nil || n < 0 {
			return semver{}, false
		}
		out.nums[i] = n
	}
	return out, true
}

// LookupChecksum finds the SHA-256 hex digest for filename in a GoReleaser
// checksums.txt document.
func LookupChecksum(checksumsText, filename string) (string, error) {
	for _, line := range strings.Split(checksumsText, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && strings.TrimPrefix(fields[1], "*") == filename {
			return fields[0], nil
		}
	}
	return "", fmt.Errorf("checksum for %s not found in checksums.txt", filename)
}

func fetchRelease(ctx context.Context, client *http.Client, url string) (ghRelease, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return ghRelease{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "head_and_shoulder-updater")
	resp, err := client.Do(req)
	if err != nil {
		return ghRelease{}, fmt.Errorf("check latest release: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return ghRelease{}, fmt.Errorf("release not found at %s", url)
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return ghRelease{}, fmt.Errorf("GitHub API returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var rel ghRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&rel); err != nil {
		return ghRelease{}, fmt.Errorf("parse release metadata: %w", err)
	}
	if rel.TagName == "" {
		return ghRelease{}, fmt.Errorf("release metadata contained empty tag_name")
	}
	return rel, nil
}

func downloadBytes(ctx context.Context, client *http.Client, url string, maxBytes int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "head_and_shoulder-updater")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d from %s", resp.StatusCode, url)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("download exceeded %d byte safety limit", maxBytes)
	}
	return data, nil
}

func findAsset(assets []ghAsset, name string) *ghAsset {
	for i := range assets {
		if assets[i].Name == name {
			return &assets[i]
		}
	}
	return nil
}

func extractFromTarGz(archive []byte, wantName string) ([]byte, error) {
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if hdr.Typeflag == tar.TypeReg && filepath.Base(hdr.Name) == wantName {
			return io.ReadAll(io.LimitReader(tr, MaxArchiveBytes))
		}
	}
	return nil, fmt.Errorf("binary %q not found in tar.gz archive", wantName)
}

func extractFromZip(archive []byte, wantName string) ([]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		return nil, err
	}
	for _, f := range zr.File {
		if !f.FileInfo().IsDir() && strings.EqualFold(filepath.Base(f.Name), wantName) {
			rc, err := f.Open()
			if err != nil {
				return nil, err
			}
			defer rc.Close()
			return io.ReadAll(io.LimitReader(rc, MaxArchiveBytes))
		}
	}
	return nil, fmt.Errorf("binary %q not found in zip archive", wantName)
}

func replaceExecutable(exePath string, newBytes []byte, goos string) error {
	dir := filepath.Dir(exePath)
	tmp, err := os.CreateTemp(dir, ".hs-update-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(newBytes); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o755); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}

	if goos == "windows" {
		oldPath := exePath + ".old"
		_ = os.Remove(oldPath)
		hadOld := false
		if _, err := os.Stat(exePath); err == nil {
			if err := os.Rename(exePath, oldPath); err != nil {
				return err
			}
			hadOld = true
		}
		if err := os.Rename(tmpPath, exePath); err != nil {
			if hadOld {
				_ = os.Rename(oldPath, exePath)
			}
			return err
		}
		cleanupTmp = false
		// Best-effort remove .old; on a live Windows process this fails until next startup.
		_ = os.Remove(oldPath)
		return nil
	}

	if err := os.Rename(tmpPath, exePath); err != nil {
		return err
	}
	cleanupTmp = false
	return nil
}
