package version

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func testRawAssetName() string {
	name := fmt.Sprintf("agy-byom-%s-%s", runtime.GOOS, runtime.GOARCH)
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return name
}

func makeTarGz(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, content := range files {
		hdr := &tar.Header{
			Name: name,
			Mode: 0o755,
			Size: int64(len(content)),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeZip(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func sha256Hex(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

func TestStageReleaseRawBinaryAndSwap(t *testing.T) {
	assetName := testRawAssetName()
	payload := []byte("#!/bin/sh\necho v9.9.9\n")
	sums := sha256Hex(payload) + "  " + assetName + "\n"

	var srv *httptest.Server
	var gotAPIPath string
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/" + DefaultUpdateRepo + "/releases/latest":
			gotAPIPath = r.URL.Path
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v9.9.9",
				"html_url": "https://example.test/releases/v9.9.9",
				"assets": []map[string]any{
					{"name": assetName, "browser_download_url": srv.URL + "/dl/" + assetName, "size": len(payload)},
					{"name": "SHA256SUMS.txt", "browser_download_url": srv.URL + "/dl/SHA256SUMS.txt", "size": len(sums)},
				},
			})
		case "/dl/" + assetName:
			_, _ = w.Write(payload)
		case "/dl/SHA256SUMS.txt":
			_, _ = w.Write([]byte(sums))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	targetBin := filepath.Join(dir, "agy-byom")
	if runtime.GOOS == "windows" {
		targetBin += ".exe"
	}
	if err := os.WriteFile(targetBin, []byte("old-binary"), 0o755); err != nil {
		t.Fatal(err)
	}

	targetBin, err := filepath.EvalSymlinks(targetBin)
	if err != nil {
		t.Fatal(err)
	}
	res, err := StageRelease(context.Background(), ApplyOptions{
		CurrentVersion: "1.5.1",
		TargetBinary:   targetBin,
		Client:         srv.Client(),
		APIBaseURL:     srv.URL,
	})
	if err != nil {
		t.Fatalf("StageRelease: %v", err)
	}
	if gotAPIPath != "/repos/"+DefaultUpdateRepo+"/releases/latest" {
		t.Fatalf("API path = %q, want %q", gotAPIPath, "/repos/"+DefaultUpdateRepo+"/releases/latest")
	}
	if res.Repo != DefaultUpdateRepo || res.CustomRepoWarning != "" {
		t.Fatalf("unexpected repo/warning: %+v", res)
	}
	if res.UpToDate || res.LatestVersion != "9.9.9" || res.TargetVersion != "9.9.9" {
		t.Fatalf("unexpected version fields: %+v", res)
	}
	wantTarget, err := filepath.EvalSymlinks(targetBin)
	if err != nil {
		t.Fatalf("resolve target path: %v", err)
	}
	if res.StagedPath == "" || res.BinaryPath != wantTarget {
		t.Fatalf("unexpected paths: %+v, want binary path %q", res, wantTarget)
	}
	gotStaged, err := os.ReadFile(res.StagedPath)
	if err != nil || !bytes.Equal(gotStaged, payload) {
		t.Fatalf("staged content mismatch: err=%v len=%d", err, len(gotStaged))
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(res.StagedPath)
		if err != nil || info.Mode().Perm() != 0o755 {
			t.Fatalf("staged mode = %v, err=%v; want 0755", info.Mode().Perm(), err)
		}
	}

	// Ensure no .lock/.bak or extra download files remain in dir.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected only target and staged file in %s, got %d entries", dir, len(entries))
	}

	// Swap staged binary into targetBin.
	if err := SwapBinary(res.StagedPath, res.BinaryPath); err != nil {
		t.Fatalf("SwapBinary: %v", err)
	}
	gotTarget, err := os.ReadFile(targetBin)
	if err != nil || !bytes.Equal(gotTarget, payload) {
		t.Fatalf("swapped binary content mismatch: err=%v", err)
	}
	if _, err := os.Stat(res.StagedPath); !os.IsNotExist(err) {
		t.Fatalf("staged file still exists after SwapBinary: %v", err)
	}
}

func TestStageReleaseArchivesAndCustomRepoWarning(t *testing.T) {
	baseName := fmt.Sprintf("agy-byom-%s-%s", runtime.GOOS, runtime.GOARCH)
	binEntry := "agy-byom"
	if runtime.GOOS == "windows" {
		binEntry = "agy-byom.exe"
	}
	binBytes := []byte("extracted-executable-bytes")

	cases := []struct {
		name      string
		assetName string
		archive   []byte
	}{
		{
			name:      "tar.gz",
			assetName: baseName + ".tar.gz",
			archive:   makeTarGz(t, map[string][]byte{"dist/" + binEntry: binBytes}),
		},
		{
			name:      "zip",
			assetName: baseName + ".zip",
			archive:   makeZip(t, map[string][]byte{"nested/" + binEntry: binBytes}),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sums := sha256Hex(tc.archive) + "  *" + tc.assetName + "\n"
			var srv *httptest.Server
			srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/repos/custom-org/agy-fork/releases/latest":
					_ = json.NewEncoder(w).Encode(map[string]any{
						"tag_name": "v2.0.0",
						"html_url": "https://example.test/releases/v2.0.0",
						"assets": []map[string]any{
							{"name": tc.assetName, "browser_download_url": srv.URL + "/dl/" + tc.assetName, "size": len(tc.archive)},
							{"name": "SHA256SUMS.txt", "browser_download_url": srv.URL + "/dl/SHA256SUMS.txt", "size": len(sums)},
						},
					})
				case "/dl/" + tc.assetName:
					_, _ = w.Write(tc.archive)
				case "/dl/SHA256SUMS.txt":
					_, _ = w.Write([]byte(sums))
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()

			dir := t.TempDir()
			target := filepath.Join(dir, "agy-byom")
			res, err := StageRelease(context.Background(), ApplyOptions{
				Repo:           "custom-org/agy-fork",
				CurrentVersion: "1.5.1",
				TargetBinary:   target,
				Client:         srv.Client(),
				APIBaseURL:     srv.URL,
			})
			if err != nil {
				t.Fatalf("StageRelease(%s): %v", tc.name, err)
			}
			if res.CustomRepoWarning == "" {
				t.Fatal("expected CustomRepoWarning when Repo != DefaultUpdateRepo")
			}
			got, err := os.ReadFile(res.StagedPath)
			if err != nil || !bytes.Equal(got, binBytes) {
				t.Fatalf("extracted binary = %q, err=%v; want %q", got, err, binBytes)
			}
			entries, _ := os.ReadDir(dir)
			if len(entries) != 1 {
				t.Fatalf("expected only staged file in %s, got %d entries", dir, len(entries))
			}
		})
	}
}

func TestStageReleaseUpToDateAndForce(t *testing.T) {
	assetName := testRawAssetName()
	payload := []byte("forced-binary")
	sums := sha256Hex(payload) + "  " + assetName + "\n"

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/" + DefaultUpdateRepo + "/releases/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v1.5.1",
				"html_url": "https://example.test/releases/v1.5.1",
				"assets": []map[string]any{
					{"name": assetName, "browser_download_url": srv.URL + "/dl/" + assetName, "size": len(payload)},
					{"name": "SHA256SUMS.txt", "browser_download_url": srv.URL + "/dl/SHA256SUMS.txt", "size": len(sums)},
				},
			})
		case "/dl/" + assetName:
			_, _ = w.Write(payload)
		case "/dl/SHA256SUMS.txt":
			_, _ = w.Write([]byte(sums))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	target := filepath.Join(dir, "agy-byom")

	res, err := StageRelease(context.Background(), ApplyOptions{
		CurrentVersion: "1.5.1",
		TargetBinary:   target,
		Client:         srv.Client(),
		APIBaseURL:     srv.URL,
	})
	if err != nil {
		t.Fatalf("StageRelease up-to-date: %v", err)
	}
	if !res.UpToDate || res.StagedPath != "" {
		t.Fatalf("expected UpToDate=true and empty StagedPath, got %+v", res)
	}

	forced, err := StageRelease(context.Background(), ApplyOptions{
		CurrentVersion: "1.5.1",
		TargetBinary:   target,
		Force:          true,
		Client:         srv.Client(),
		APIBaseURL:     srv.URL,
	})
	if err != nil {
		t.Fatalf("StageRelease(Force): %v", err)
	}
	if forced.UpToDate || forced.StagedPath == "" {
		t.Fatalf("expected Force=true to stage binary, got %+v", forced)
	}
}

func TestStageReleaseFailClosedCases(t *testing.T) {
	assetName := testRawAssetName()
	payload := []byte("real-binary")
	wrongSum := strings.Repeat("0", 64) + "  " + assetName + "\n"

	t.Run("invalid repo", func(t *testing.T) {
		_, err := StageRelease(context.Background(), ApplyOptions{Repo: "../evil"})
		if err == nil {
			t.Fatal("expected error for invalid repo")
		}
	})

	for _, tc := range []struct {
		name    string
		release map[string]any
		sums    string
		wantErr string
	}{
		{
			name:    "rejects draft",
			release: map[string]any{"tag_name": "v9.9.9", "draft": true},
			wantErr: "draft",
		},
		{
			name:    "rejects prerelease",
			release: map[string]any{"tag_name": "v9.9.9-rc.1", "prerelease": true},
			wantErr: "prerelease",
		},
		{
			name: "missing SHA256SUMS.txt",
			release: map[string]any{
				"tag_name": "v9.9.9",
				"assets":   []map[string]any{{"name": assetName, "browser_download_url": "PLACEHOLDER_DL"}},
			},
			wantErr: "SHA256SUMS.txt",
		},
		{
			name: "missing checksum entry",
			release: map[string]any{
				"tag_name": "v9.9.9",
				"assets": []map[string]any{
					{"name": assetName, "browser_download_url": "PLACEHOLDER_DL"},
					{"name": "SHA256SUMS.txt", "browser_download_url": "PLACEHOLDER_SUMS"},
				},
			},
			sums:    strings.Repeat("a", 64) + "  other-asset\n",
			wantErr: "no checksum entry",
		},
		{
			name: "checksum mismatch",
			release: map[string]any{
				"tag_name": "v9.9.9",
				"assets": []map[string]any{
					{"name": assetName, "browser_download_url": "PLACEHOLDER_DL"},
					{"name": "SHA256SUMS.txt", "browser_download_url": "PLACEHOLDER_SUMS"},
				},
			},
			sums:    wrongSum,
			wantErr: "checksum mismatch",
		},
		{
			name: "asset exceeds size limit",
			release: map[string]any{
				"tag_name": "v9.9.9",
				"assets": []map[string]any{
					{"name": assetName, "browser_download_url": "PLACEHOLDER_DL", "size": maxReleaseAssetBytes + 1},
					{"name": "SHA256SUMS.txt", "browser_download_url": "PLACEHOLDER_SUMS"},
				},
			},
			sums:    sha256Hex(payload) + "  " + assetName + "\n",
			wantErr: "exceeds",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var srv *httptest.Server
			srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/repos/" + DefaultUpdateRepo + "/releases/latest":
					raw, _ := json.Marshal(tc.release)
					s := strings.ReplaceAll(string(raw), "PLACEHOLDER_DL", srv.URL+"/dl/"+assetName)
					s = strings.ReplaceAll(s, "PLACEHOLDER_SUMS", srv.URL+"/dl/SHA256SUMS.txt")
					_, _ = w.Write([]byte(s))
				case "/dl/" + assetName:
					_, _ = w.Write(payload)
				case "/dl/SHA256SUMS.txt":
					_, _ = w.Write([]byte(tc.sums))
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()

			dir := t.TempDir()
			_, err := StageRelease(context.Background(), ApplyOptions{
				CurrentVersion: "1.5.1",
				TargetBinary:   filepath.Join(dir, "agy-byom"),
				Client:         srv.Client(),
				APIBaseURL:     srv.URL,
			})
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("StageRelease(%s) error = %v, want substring %q", tc.name, err, tc.wantErr)
			}
			if entries, _ := os.ReadDir(dir); len(entries) != 0 {
				t.Fatalf("StageRelease(%s) left clutter files in %s: %d", tc.name, dir, len(entries))
			}
		})
	}
}

func TestHardenedUpdateClientStripsCredentialsOnCrossOriginRedirect(t *testing.T) {
	var seenAuth string
	var seenCookie string
	dst := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuth = r.Header.Get("Authorization")
		seenCookie = r.Header.Get("Cookie")
		w.WriteHeader(http.StatusOK)
	}))
	defer dst.Close()

	src := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, dst.URL+"/asset", http.StatusFound)
	}))
	defer src.Close()

	client := hardenedUpdateClient(src.Client(), true)
	req, err := http.NewRequest(http.MethodGet, src.URL+"/start", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer secret-token")
	req.Header.Set("Cookie", "session=secret")

	res, err := client.Do(req)
	if err != nil {
		t.Fatalf("client.Do: %v", err)
	}
	res.Body.Close()

	if seenAuth != "" || seenCookie != "" {
		t.Fatalf("cross-origin redirect leaked headers: auth=%q cookie=%q", seenAuth, seenCookie)
	}
}

func TestCleanupStaleUpdateFiles(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "agy-byom.exe")
	keepFiles := []string{
		"agy-byom.exe",
		"config.json",
		"other-tool.old",
	}
	staleFiles := []string{
		".agy-byom-stage-12345",
		".agy-byom-stage-67890.exe",
		".agy-byom-copy-11111.exe",
		".agy-byom-dl-22222",
		".agy-byom-swap-33333",
		"agy-byom.exe.old",
		"agy-byom.exe.old.1700000000000",
		"agy-byom.old",
		"agy-byom.old.20261209",
	}
	for _, name := range append(keepFiles, staleFiles...) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("data"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Directories matching stale prefixes must not be removed.
	staleDir := filepath.Join(dir, ".agy-byom-stage-dir")
	if err := os.Mkdir(staleDir, 0o755); err != nil {
		t.Fatal(err)
	}

	CleanupStaleUpdateFiles(target)

	for _, name := range keepFiles {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("expected kept file %s to exist: %v", name, err)
		}
	}
	if _, err := os.Stat(staleDir); err != nil {
		t.Fatalf("expected directory %s to remain untouched: %v", staleDir, err)
	}
	for _, name := range staleFiles {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatalf("expected stale file %s to be removed, stat err=%v", name, err)
		}
	}

	// Empty path and missing directories must be safe no-ops.
	CleanupStaleUpdateFiles("")
	CleanupStaleUpdateFiles(filepath.Join(dir, "nonexistent", "agy-byom"))
}
