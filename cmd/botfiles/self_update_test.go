package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func buildTestTarGz(t *testing.T, entries map[string][]byte, symlinkName string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range entries {
		hdr := &tar.Header{
			Name:     name,
			Mode:     0o755,
			Size:     int64(len(body)),
			Typeflag: tar.TypeReg,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if symlinkName != "" {
		hdr := &tar.Header{
			Name:     symlinkName,
			Typeflag: tar.TypeSymlink,
			Linkname: "/etc/passwd",
		}
		if err := tw.WriteHeader(hdr); err != nil {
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

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestDetectInstallMethod(t *testing.T) {
	cases := []struct {
		name        string
		exe         string
		miseDataDir string
		want        installMethod
	}{
		{"mise default", "/home/u/.local/share/mise/installs/github-sdougbrown-botfiles/0.3.0/botfiles", "", installMise},
		{"mise custom dir", "/opt/custom-mise/installs/botfiles/0.3.0/botfiles", "/opt/custom-mise", installMise},
		{"homebrew cask", "/opt/homebrew/Caskroom/botfiles/0.3.0/botfiles", "", installHomebrewCask},
		{"homebrew cellar", "/usr/local/Cellar/botfiles/0.3.0/bin/botfiles", "", installHomebrewFormula},
		{"system usr bin", "/usr/bin/botfiles", "", installSystemPackage},
		{"system usr sbin", "/usr/sbin/botfiles", "", installSystemPackage},
		{"standalone local bin", "/home/u/.local/bin/botfiles", "", installStandalone},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := detectInstallMethod(tc.exe, tc.miseDataDir); got != tc.want {
				t.Errorf("detectInstallMethod(%q, %q) = %s, want %s", tc.exe, tc.miseDataDir, got, tc.want)
			}
		})
	}
}

func TestNormalizeTargetVersion(t *testing.T) {
	good := map[string]string{
		"":           "latest",
		"latest":     "latest",
		"0.3.0":      "v0.3.0",
		"v0.3.0":     "v0.3.0",
		"0.4.0-rc.1": "v0.4.0-rc.1",
	}
	for in, want := range good {
		got, err := normalizeTargetVersion(in)
		if err != nil || got != want {
			t.Errorf("normalizeTargetVersion(%q) = (%q, %v), want (%q, nil)", in, got, err, want)
		}
	}
	for _, bad := range []string{"-v0.3.0", "../0.3.0", "0.3.0?x=1", "abc", "v0.3.0 extra", "v"} {
		if _, err := normalizeTargetVersion(bad); err == nil {
			t.Errorf("normalizeTargetVersion(%q) succeeded, want error", bad)
		}
	}
}

func TestSelfUpdateMiseAndHomebrewDelegation(t *testing.T) {
	var ranName string
	var ranArgs []string
	recorder := func(name string, args []string, stdout, stderr io.Writer) error {
		ranName = name
		ranArgs = append([]string(nil), args...)
		return nil
	}

	// Mise latest + pinned + dry-run.
	miseCfg := &selfUpdateConfig{
		currentVersion: "v0.3.0",
		exePath:        "/home/u/.local/share/mise/installs/github-sdougbrown-botfiles/0.3.0/botfiles",
		runCmd:         recorder,
	}
	var stdout, stderr bytes.Buffer
	if err := runSelfUpdateWithConfig([]string{"--version", "v0.4.0"}, miseCfg, &stdout, &stderr); err != nil {
		t.Fatalf("mise self-update: %v", err)
	}
	if ranName != "mise" || strings.Join(ranArgs, " ") != "use --global github:sdougbrown/botfiles@0.4.0" {
		t.Fatalf("mise ran %s %v", ranName, ranArgs)
	}

	ranName, ranArgs = "", nil
	stdout.Reset()
	if err := runSelfUpdateWithConfig([]string{"--dry-run"}, miseCfg, &stdout, &stderr); err != nil {
		t.Fatalf("mise dry-run: %v", err)
	}
	if ranName != "" || !strings.Contains(stdout.String(), "would run: mise use --global github:sdougbrown/botfiles@latest") {
		t.Fatalf("mise dry-run ran=%q stdout=%q", ranName, stdout.String())
	}

	// Homebrew cask and formula delegate appropriately; pinned version fails closed.
	brewCaskCfg := &selfUpdateConfig{
		currentVersion: "v0.3.0",
		exePath:        "/opt/homebrew/Caskroom/botfiles/0.3.0/botfiles",
		runCmd:         recorder,
	}
	if err := runSelfUpdateWithConfig(nil, brewCaskCfg, &stdout, &stderr); err != nil {
		t.Fatalf("brew cask self-update: %v", err)
	}
	if ranName != "brew" || strings.Join(ranArgs, " ") != "upgrade --cask botfiles" {
		t.Fatalf("brew cask ran %s %v", ranName, ranArgs)
	}
	if err := runSelfUpdateWithConfig([]string{"--version", "0.3.0"}, brewCaskCfg, &stdout, &stderr); err == nil || !strings.Contains(err.Error(), "Homebrew") {
		t.Fatalf("brew pinned = %v, want Homebrew error", err)
	}

	brewFormulaCfg := &selfUpdateConfig{
		currentVersion: "v0.3.0",
		exePath:        "/usr/local/Cellar/botfiles/0.3.0/bin/botfiles",
		runCmd:         recorder,
	}
	if err := runSelfUpdateWithConfig(nil, brewFormulaCfg, &stdout, &stderr); err != nil {
		t.Fatalf("brew formula self-update: %v", err)
	}
	if ranName != "brew" || strings.Join(ranArgs, " ") != "upgrade botfiles" {
		t.Fatalf("brew formula ran %s %v", ranName, ranArgs)
	}

	// System package refuses self-update.
	sysCfg := &selfUpdateConfig{
		currentVersion: "v0.3.0",
		exePath:        "/usr/bin/botfiles",
		runCmd:         recorder,
	}
	if err := runSelfUpdateWithConfig(nil, sysCfg, &stdout, &stderr); err == nil || !strings.Contains(err.Error(), "system package") {
		t.Fatalf("system package = %v, want system package error", err)
	}
}

func TestSelfUpdateStandaloneFlowAndVerification(t *testing.T) {
	newBin := []byte("#!/bin/sh\necho botfiles v0.4.0\n")
	archive := buildTestTarGz(t, map[string][]byte{
		"botfiles":  newBin,
		"README.md": []byte("readme"),
	}, "")
	archiveName := "botfiles_linux_amd64.tar.gz"
	checksumBody := fmt.Sprintf("%s  %s\n", sha256Hex(archive), archiveName)

	var srvURL string
	var apiAuthHeader, assetAuthHeader string
	var tagsRouteHits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/sdougbrown/botfiles/releases/latest", "/repos/sdougbrown/botfiles/releases/tags/v0.4.0":
			if r.URL.Path == "/repos/sdougbrown/botfiles/releases/tags/v0.4.0" {
				tagsRouteHits++
			}
			apiAuthHeader = r.Header.Get("Authorization")
			rel := githubRelease{
				TagName: "v0.4.0",
				Assets: []githubAsset{
					{Name: archiveName, BrowserDownloadURL: srvURL + "/dl/" + archiveName},
					{Name: "checksums.txt", BrowserDownloadURL: srvURL + "/dl/checksums.txt"},
				},
			}
			_ = json.NewEncoder(w).Encode(rel)
		case "/dl/" + archiveName:
			assetAuthHeader = r.Header.Get("Authorization")
			_, _ = w.Write(archive)
		case "/dl/checksums.txt":
			assetAuthHeader = r.Header.Get("Authorization")
			_, _ = w.Write([]byte(checksumBody))
		case "/redirect-to-http":
			http.Redirect(w, r, "http://example.com/evil.tar.gz", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	exePath := filepath.Join(t.TempDir(), "botfiles")
	if err := os.WriteFile(exePath, []byte("old-binary"), 0o700); err != nil {
		t.Fatal(err)
	}

	cfg := &selfUpdateConfig{
		currentVersion: "v0.3.0",
		exePath:        exePath,
		goos:           "linux",
		goarch:         "amd64",
		apiBase:        srv.URL,
		httpClient:     srv.Client(),
		githubToken:    "secret-token",
	}

	// --check reports availability without modifying binary.
	var stdout, stderr bytes.Buffer
	if err := runSelfUpdateWithConfig([]string{"--check"}, cfg, &stdout, &stderr); err != nil {
		t.Fatalf("check: %v", err)
	}
	if !strings.Contains(stdout.String(), "v0.3.0 -> v0.4.0 available") {
		t.Fatalf("check stdout = %q", stdout.String())
	}

	// --dry-run does not modify binary.
	stdout.Reset()
	if err := runSelfUpdateWithConfig([]string{"--dry-run"}, cfg, &stdout, &stderr); err != nil {
		t.Fatalf("dry-run: %v", err)
	}
	if !strings.Contains(stdout.String(), "would update") {
		t.Fatalf("dry-run stdout = %q", stdout.String())
	}
	if got, _ := os.ReadFile(exePath); string(got) != "old-binary" {
		t.Fatalf("dry-run modified binary: %q", string(got))
	}

	// Real standalone update verifies checksum and atomically swaps binary.
	stdout.Reset()
	if err := runSelfUpdateWithConfig(nil, cfg, &stdout, &stderr); err != nil {
		t.Fatalf("standalone update: %v", err)
	}
	if !strings.Contains(stdout.String(), "updated botfiles v0.3.0 -> v0.4.0") {
		t.Fatalf("update stdout = %q", stdout.String())
	}
	gotBin, err := os.ReadFile(exePath)
	if err != nil || !bytes.Equal(gotBin, newBin) {
		t.Fatalf("replaced binary = %q, %v", string(gotBin), err)
	}
	info, err := os.Stat(exePath)
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("binary mode = %o, want preserved 0700 (%v)", info.Mode().Perm(), err)
	}
	if apiAuthHeader != "Bearer secret-token" {
		t.Errorf("api Authorization = %q, want Bearer token", apiAuthHeader)
	}
	if assetAuthHeader != "" {
		t.Errorf("asset download leaked Authorization header: %q", assetAuthHeader)
	}

	// Already up to date skips replacement.
	cfg.currentVersion = "v0.4.0"
	stdout.Reset()
	if err := runSelfUpdateWithConfig(nil, cfg, &stdout, &stderr); err != nil {
		t.Fatalf("already up to date: %v", err)
	}
	if !strings.Contains(stdout.String(), "already up to date") {
		t.Fatalf("stdout = %q", stdout.String())
	}

	// Newer local version does not silently downgrade on latest.
	cfg.currentVersion = "v0.5.0"
	stdout.Reset()
	if err := runSelfUpdateWithConfig(nil, cfg, &stdout, &stderr); err != nil {
		t.Fatalf("newer version: %v", err)
	}
	if !strings.Contains(stdout.String(), "is newer than latest release") {
		t.Fatalf("stdout = %q", stdout.String())
	}

	// Explicit --version pin hits the tags endpoint and allows downgrading from v0.5.0.
	stdout.Reset()
	if err := runSelfUpdateWithConfig([]string{"--check", "--version", "v0.4.0"}, cfg, &stdout, &stderr); err != nil {
		t.Fatalf("pinned check: %v", err)
	}
	if !strings.Contains(stdout.String(), "v0.5.0 -> v0.4.0 available") {
		t.Fatalf("pinned check stdout = %q", stdout.String())
	}
	stdout.Reset()
	if err := runSelfUpdateWithConfig([]string{"--version", "0.4.0"}, cfg, &stdout, &stderr); err != nil {
		t.Fatalf("pinned update: %v", err)
	}
	if !strings.Contains(stdout.String(), "updated botfiles v0.5.0 -> v0.4.0") {
		t.Fatalf("pinned update stdout = %q", stdout.String())
	}
	if tagsRouteHits < 2 {
		t.Errorf("tagsRouteHits = %d, want >= 2", tagsRouteHits)
	}

	// Checksum mismatch fails closed and preserves existing binary.
	cfg.currentVersion = "v0.3.0"
	checksumBody = strings.Repeat("0", 64) + "  " + archiveName + "\n"
	if err := runSelfUpdateWithConfig(nil, cfg, &stdout, &stderr); err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("bad checksum = %v, want checksum mismatch", err)
	}

	// Reject non-HTTPS download URL, untrusted HTTPS host, and redirect to untrusted host.
	httpsCfg := &selfUpdateConfig{apiBase: defaultGitHubAPIBase}
	if err := httpsCfg.validateDownloadURL("http://github.com/botfiles.tar.gz"); err == nil {
		t.Fatal("accepted non-HTTPS download URL with HTTPS apiBase")
	}
	if err := httpsCfg.validateDownloadURL("https://evil.example.com/botfiles.tar.gz"); err == nil {
		t.Fatal("accepted untrusted HTTPS host")
	}
	if err := httpsCfg.validateDownloadURL("https://objects.githubusercontent.com/release/botfiles.tar.gz"); err != nil {
		t.Fatalf("rejected trusted GitHub release host: %v", err)
	}
	if _, err := cfg.httpGet(srv.URL+"/redirect-to-http", maxMetadataBytes, false); err == nil {
		t.Fatal("followed redirect to untrusted non-loopback host")
	}

	// Reject symlink entry and empty binary in archive.
	badTar := buildTestTarGz(t, nil, "botfiles")
	if _, err := extractBinaryFromTarGz(badTar, "botfiles"); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("symlink tar = %v, want not a regular file", err)
	}
	emptyTar := buildTestTarGz(t, map[string][]byte{"./botfiles": {}}, "")
	if _, err := extractBinaryFromTarGz(emptyTar, "botfiles"); err == nil || !strings.Contains(err.Error(), "is empty") {
		t.Fatalf("empty binary tar = %v, want is empty", err)
	}
}

func TestEvaluateRelease(t *testing.T) {
	rel := &githubRelease{TagName: "v0.4.0"}
	cases := []struct {
		name    string
		current string
		target  string
		want    releaseVerdict
	}{
		{"equal version", "0.4.0", "latest", verdictUpToDate},
		{"equal with v prefix", "v0.4.0", "v0.4.0", verdictUpToDate},
		{"older on latest", "v0.3.0", "latest", verdictUpdateAvailable},
		{"newer on latest", "v0.5.0", "latest", verdictNewerLocal},
		{"newer on explicit pin", "v0.5.0", "v0.4.0", verdictUpdateAvailable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := evaluateRelease(tc.current, tc.target, rel); got != tc.want {
				t.Errorf("evaluateRelease(%q, %q, %q) = %v, want %v", tc.current, tc.target, rel.TagName, got, tc.want)
			}
		})
	}
}
