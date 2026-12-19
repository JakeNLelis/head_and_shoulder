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
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"v0.1.0", "v0.1.1", -1},
		{"v0.1.1", "v0.1.1", 0},
		{"v0.2.0", "v0.1.9", 1},
		{"dev", "v0.1.1", -1},
		{"v0.1.1-rc1", "v0.1.1", -1},
		{"v1.0.0", "v0.9.9", 1},
	}
	for _, tc := range cases {
		if got := CompareVersions(tc.a, tc.b); got != tc.want {
			t.Errorf("CompareVersions(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestAssetNameFor(t *testing.T) {
	a, b, err := AssetNameFor("v0.1.2", "linux", "arm64")
	if err != nil || a != "head_and_shoulder_0.1.2_linux_arm64.tar.gz" || b != "hs" {
		t.Fatalf("linux/arm64 = (%q, %q, %v)", a, b, err)
	}
	a, b, err = AssetNameFor("v0.1.2", "windows", "amd64")
	if err != nil || a != "head_and_shoulder_0.1.2_windows_amd64.zip" || b != "hs.exe" {
		t.Fatalf("windows/amd64 = (%q, %q, %v)", a, b, err)
	}
	if _, _, err := AssetNameFor("v0.1.2", "freebsd", "amd64"); err == nil {
		t.Fatal("expected error for unsupported OS/arch")
	}
}

func makeTarGz(t *testing.T, name string, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{
		Name:     name,
		Mode:     0o755,
		Size:     int64(len(data)),
		Typeflag: tar.TypeReg,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(data); err != nil {
		t.Fatal(err)
	}
	_ = tw.Close()
	_ = gz.Close()
	return buf.Bytes()
}

func makeZip(t *testing.T, name string, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(data); err != nil {
		t.Fatal(err)
	}
	_ = zw.Close()
	return buf.Bytes()
}

func TestApplyUpdatesTarGzAndWindowsZipWithChecksum(t *testing.T) {
	for _, tc := range []struct {
		name    string
		goos    string
		goarch  string
		binName string
		makeArc func(*testing.T, string, []byte) []byte
	}{
		{"unix-targz", "linux", "amd64", "hs", makeTarGz},
		{"windows-zip", "windows", "amd64", "hs.exe", makeZip},
	} {
		t.Run(tc.name, func(t *testing.T) {
			newPayload := []byte("new-hs-binary-v0.1.2")
			arcBytes := tc.makeArc(t, tc.binName, newPayload)
			sum := sha256.Sum256(arcBytes)
			assetName, _, err := AssetNameFor("v0.1.2", tc.goos, tc.goarch)
			if err != nil {
				t.Fatal(err)
			}
			checksums := hex.EncodeToString(sum[:]) + "  " + assetName + "\n"

			var srv *httptest.Server
			srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/latest":
					_ = json.NewEncoder(w).Encode(ghRelease{
						TagName: "v0.1.2",
						HTMLURL: srv.URL + "/releases/tag/v0.1.2",
						Assets: []ghAsset{
							{Name: assetName, BrowserDownloadURL: srv.URL + "/dl/" + assetName},
							{Name: "checksums.txt", BrowserDownloadURL: srv.URL + "/dl/checksums.txt"},
						},
					})
				case "/dl/" + assetName:
					_, _ = w.Write(arcBytes)
				case "/dl/checksums.txt":
					_, _ = w.Write([]byte(checksums))
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()

			dir := t.TempDir()
			exe := filepath.Join(dir, tc.binName)
			if err := os.WriteFile(exe, []byte("old-hs-binary-v0.1.1"), 0o755); err != nil {
				t.Fatal(err)
			}

			// CheckOnly does not modify binary.
			checkRes, err := Apply(context.Background(), Options{
				CurrentVersion: "v0.1.1",
				CheckOnly:      true,
				GOOS:           tc.goos,
				GOARCH:         tc.goarch,
				ExecutablePath: exe,
				APIBase:        srv.URL,
				HTTPClient:     srv.Client(),
			})
			if err != nil || checkRes.UpToDate || checkRes.Updated || checkRes.LatestVersion != "v0.1.2" {
				t.Fatalf("CheckOnly = %+v, err=%v", checkRes, err)
			}

			// Real Apply replaces the binary after verifying SHA-256.
			res, err := Apply(context.Background(), Options{
				CurrentVersion: "v0.1.1",
				GOOS:           tc.goos,
				GOARCH:         tc.goarch,
				ExecutablePath: exe,
				APIBase:        srv.URL,
				HTTPClient:     srv.Client(),
			})
			if err != nil || !res.Updated {
				t.Fatalf("Apply = %+v, err=%v", res, err)
			}
			got, err := os.ReadFile(exe)
			if err != nil || !bytes.Equal(got, newPayload) {
				t.Fatalf("updated binary = %q, err=%v", string(got), err)
			}
		})
	}
}

func TestApplyRejectsBadChecksumAndLeavesBinaryIntact(t *testing.T) {
	arcBytes := makeTarGz(t, "hs", []byte("tampered"))
	assetName := "head_and_shoulder_0.1.2_linux_amd64.tar.gz"
	badChecksums := strings.Repeat("0", 64) + "  " + assetName + "\n"

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest":
			_ = json.NewEncoder(w).Encode(ghRelease{
				TagName: "v0.1.2",
				Assets: []ghAsset{
					{Name: assetName, BrowserDownloadURL: srv.URL + "/dl/" + assetName},
					{Name: "checksums.txt", BrowserDownloadURL: srv.URL + "/dl/checksums.txt"},
				},
			})
		case "/dl/" + assetName:
			_, _ = w.Write(arcBytes)
		case "/dl/checksums.txt":
			_, _ = w.Write([]byte(badChecksums))
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	exe := filepath.Join(dir, "hs")
	orig := []byte("original-safe-binary")
	if err := os.WriteFile(exe, orig, 0o755); err != nil {
		t.Fatal(err)
	}

	_, err := Apply(context.Background(), Options{
		CurrentVersion: "v0.1.1",
		GOOS:           "linux",
		GOARCH:         "amd64",
		ExecutablePath: exe,
		APIBase:        srv.URL,
		HTTPClient:     srv.Client(),
	})
	if err == nil || !strings.Contains(err.Error(), "SHA-256 mismatch") {
		t.Fatalf("expected SHA-256 mismatch error, got %v", err)
	}
	got, _ := os.ReadFile(exe)
	if !bytes.Equal(got, orig) {
		t.Fatalf("original binary was modified on checksum failure: %q", string(got))
	}
}

func TestApplyAlreadyUpToDate(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(ghRelease{TagName: "v0.1.2"})
	}))
	defer srv.Close()

	res, err := Apply(context.Background(), Options{
		CurrentVersion: "v0.1.2",
		GOOS:           "linux",
		GOARCH:         "amd64",
		APIBase:        srv.URL,
		HTTPClient:     srv.Client(),
	})
	if err != nil || !res.UpToDate || res.Updated {
		t.Fatalf("expected UpToDate, got %+v err=%v", res, err)
	}
}
