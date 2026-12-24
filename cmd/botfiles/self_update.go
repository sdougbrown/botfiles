package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	releaseOwner         = "sdougbrown"
	releaseRepo          = "botfiles"
	defaultGitHubAPIBase = "https://api.github.com"
	miseToolSpec         = "github:sdougbrown/botfiles"

	maxMetadataBytes = 1 << 20   // 1 MiB
	maxChecksumBytes = 256 << 10 // 256 KiB
	maxArchiveBytes  = 64 << 20  // 64 MiB
	maxBinaryBytes   = 64 << 20  // 64 MiB
)

type installMethod int

const (
	installStandalone installMethod = iota
	installMise
	installHomebrew
	installSystemPackage
)

func (m installMethod) String() string {
	switch m {
	case installMise:
		return "mise"
	case installHomebrew:
		return "homebrew"
	case installSystemPackage:
		return "system-package"
	default:
		return "standalone"
	}
}

type selfUpdateConfig struct {
	currentVersion string
	exePath        string
	miseDataDir    string
	goos           string
	goarch         string
	apiBase        string
	httpClient     *http.Client
	runCmd         func(name string, args []string, stdout, stderr io.Writer) error
	githubToken    string
}

func defaultSelfUpdateConfig() (*selfUpdateConfig, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("locate executable: %w", err)
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	token := strings.TrimSpace(os.Getenv("GITHUB_TOKEN"))
	if token == "" {
		token = strings.TrimSpace(os.Getenv("GH_TOKEN"))
	}
	return &selfUpdateConfig{
		currentVersion: version,
		exePath:        exe,
		miseDataDir:    strings.TrimSpace(os.Getenv("MISE_DATA_DIR")),
		goos:           runtime.GOOS,
		goarch:         runtime.GOARCH,
		apiBase:        defaultGitHubAPIBase,
		httpClient:     &http.Client{Timeout: 60 * time.Second},
		runCmd:         runExternalCommand,
		githubToken:    token,
	}, nil
}

func runExternalCommand(name string, args []string, stdout, stderr io.Writer) error {
	cmd := exec.Command(name, args...)
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		cmd.Dir = home
	}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	return cmd.Run()
}

func runSelfUpdate(args []string, stdout, stderr io.Writer) error {
	cfg, err := defaultSelfUpdateConfig()
	if err != nil {
		return fmt.Errorf("self-update: %w", err)
	}
	return runSelfUpdateWithConfig(args, cfg, stdout, stderr)
}

func runSelfUpdateWithConfig(args []string, cfg *selfUpdateConfig, stdout, stderr io.Writer) error {
	var targetRaw string
	var checkOnly, dryRun bool
	fs := flagSet("self-update", stderr)
	fs.StringVar(&targetRaw, "version", "latest", "target version (e.g. 0.3.0, v0.3.0, or latest)")
	fs.BoolVar(&checkOnly, "check", false, "check whether a newer version is available without modifying anything")
	fs.BoolVar(&dryRun, "dry-run", false, "report how the upgrade would run without modifying anything")
	fs.Usage = func() {
		fmt.Fprintf(stderr, "Usage: botfiles self-update [flags]\n\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return exitf(2, "self-update: unexpected argument %q", fs.Arg(0))
	}

	target, err := normalizeTargetVersion(targetRaw)
	if err != nil {
		return exitf(2, "self-update: %v", err)
	}

	method := detectInstallMethod(cfg.exePath, cfg.miseDataDir)

	if checkOnly {
		rel, err := cfg.fetchRelease(target)
		if err != nil {
			return fmt.Errorf("self-update: %w", err)
		}
		if sameVersion(cfg.currentVersion, rel.TagName) {
			fmt.Fprintf(stdout, "botfiles %s is up to date (installed via %s)\n", cfg.currentVersion, method)
			return nil
		}
		fmt.Fprintf(stdout, "botfiles %s -> %s available (installed via %s)\n", cfg.currentVersion, rel.TagName, method)
		return nil
	}

	switch method {
	case installMise:
		specVer := "latest"
		if target != "latest" {
			specVer = strings.TrimPrefix(target, "v")
		}
		cmdArgs := []string{"use", "--global", miseToolSpec + "@" + specVer}
		if dryRun {
			fmt.Fprintf(stdout, "would run: mise %s\n", strings.Join(cmdArgs, " "))
			return nil
		}
		if err := cfg.runCmd("mise", cmdArgs, stdout, stderr); err != nil {
			return fmt.Errorf("self-update: mise %s: %w", strings.Join(cmdArgs, " "), err)
		}
		return nil

	case installHomebrew:
		if target != "latest" {
			return fmt.Errorf("self-update: botfiles is installed via Homebrew; Homebrew casks only upgrade to latest (omit --version)")
		}
		cmdArgs := []string{"upgrade", "--cask", "botfiles"}
		if dryRun {
			fmt.Fprintf(stdout, "would run: brew %s\n", strings.Join(cmdArgs, " "))
			return nil
		}
		if err := cfg.runCmd("brew", cmdArgs, stdout, stderr); err != nil {
			return fmt.Errorf("self-update: brew %s: %w", strings.Join(cmdArgs, " "), err)
		}
		return nil

	case installSystemPackage:
		return fmt.Errorf("self-update: botfiles at %s is managed by a system package; upgrade it with your system package manager", cfg.exePath)

	default:
		return cfg.updateStandalone(target, dryRun, stdout)
	}
}

func detectInstallMethod(exePath, miseDataDir string) installMethod {
	cleaned := filepath.Clean(exePath)
	if miseDataDir != "" {
		miseInstalls := filepath.Join(filepath.Clean(miseDataDir), "installs")
		if isUnderDir(miseInstalls, cleaned) {
			return installMise
		}
	}
	slashed := filepath.ToSlash(cleaned)
	if strings.Contains(slashed, "/mise/installs/") {
		return installMise
	}
	if strings.Contains(slashed, "/Caskroom/botfiles/") || strings.Contains(slashed, "/Cellar/botfiles/") {
		return installHomebrew
	}
	if slashed == "/usr/bin/botfiles" || slashed == "/usr/sbin/botfiles" {
		return installSystemPackage
	}
	return installStandalone
}

func isUnderDir(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func normalizeTargetVersion(raw string) (string, error) {
	v := strings.TrimSpace(raw)
	if v == "" || v == "latest" {
		return "latest", nil
	}
	trimmed := strings.TrimPrefix(v, "v")
	if trimmed == "" || trimmed[0] < '0' || trimmed[0] > '9' {
		return "", fmt.Errorf("invalid version %q (want e.g. 0.3.0, v0.3.0, or latest)", raw)
	}
	for _, r := range trimmed {
		switch {
		case r >= '0' && r <= '9', r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r == '.', r == '-', r == '+', r == '_':
		default:
			return "", fmt.Errorf("invalid version %q (contains unsupported character %q)", raw, r)
		}
	}
	return "v" + trimmed, nil
}

func sameVersion(a, b string) bool {
	return strings.TrimPrefix(strings.TrimSpace(a), "v") == strings.TrimPrefix(strings.TrimSpace(b), "v")
}

type githubRelease struct {
	TagName string        `json:"tag_name"`
	Assets  []githubAsset `json:"assets"`
}

type githubAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

func (c *selfUpdateConfig) fetchRelease(target string) (*githubRelease, error) {
	endpoint := strings.TrimRight(c.apiBase, "/") + "/repos/" + releaseOwner + "/" + releaseRepo + "/releases/latest"
	if target != "latest" {
		endpoint = strings.TrimRight(c.apiBase, "/") + "/repos/" + releaseOwner + "/" + releaseRepo + "/releases/tags/" + url.PathEscape(target)
	}
	data, err := c.httpGet(endpoint, maxMetadataBytes)
	if err != nil {
		return nil, fmt.Errorf("fetch release metadata: %w", err)
	}
	var rel githubRelease
	if err := json.Unmarshal(data, &rel); err != nil {
		return nil, fmt.Errorf("parse release metadata: %w", err)
	}
	if strings.TrimSpace(rel.TagName) == "" {
		return nil, errors.New("release metadata missing tag_name")
	}
	return &rel, nil
}

func (c *selfUpdateConfig) updateStandalone(target string, dryRun bool, stdout io.Writer) error {
	rel, err := c.fetchRelease(target)
	if err != nil {
		return fmt.Errorf("self-update: %w", err)
	}
	if sameVersion(c.currentVersion, rel.TagName) {
		fmt.Fprintf(stdout, "botfiles %s is already up to date\n", c.currentVersion)
		return nil
	}

	archiveName := fmt.Sprintf("botfiles_%s_%s.tar.gz", c.goos, c.goarch)
	archiveURL := findAssetURL(rel.Assets, archiveName)
	if archiveURL == "" {
		return fmt.Errorf("self-update: release %s has no asset %q", rel.TagName, archiveName)
	}
	checksumsURL := findAssetURL(rel.Assets, "checksums.txt")
	if checksumsURL == "" {
		return fmt.Errorf("self-update: release %s has no checksums.txt", rel.TagName)
	}

	if dryRun {
		fmt.Fprintf(stdout, "would update %s: %s -> %s (%s)\n", c.exePath, c.currentVersion, rel.TagName, archiveName)
		return nil
	}

	checksumData, err := c.httpGet(checksumsURL, maxChecksumBytes)
	if err != nil {
		return fmt.Errorf("self-update: download checksums.txt: %w", err)
	}
	wantHash, err := lookupChecksum(checksumData, archiveName)
	if err != nil {
		return fmt.Errorf("self-update: %w", err)
	}

	archiveData, err := c.httpGet(archiveURL, maxArchiveBytes)
	if err != nil {
		return fmt.Errorf("self-update: download %s: %w", archiveName, err)
	}
	sum := sha256.Sum256(archiveData)
	gotHash := hex.EncodeToString(sum[:])
	if subtle.ConstantTimeCompare([]byte(gotHash), []byte(wantHash)) != 1 {
		return fmt.Errorf("self-update: checksum mismatch for %s (got %s, want %s)", archiveName, gotHash, wantHash)
	}

	binaryData, err := extractBinaryFromTarGz(archiveData, "botfiles")
	if err != nil {
		return fmt.Errorf("self-update: extract %s: %w", archiveName, err)
	}
	if err := replaceBinaryAtomic(c.exePath, binaryData); err != nil {
		return fmt.Errorf("self-update: install binary at %s: %w", c.exePath, err)
	}
	fmt.Fprintf(stdout, "updated botfiles %s -> %s (%s)\n", c.currentVersion, rel.TagName, c.exePath)
	return nil
}

func (c *selfUpdateConfig) httpGet(rawURL string, maxBytes int64) ([]byte, error) {
	if err := c.validateDownloadURL(rawURL); err != nil {
		return nil, err
	}
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "botfiles/"+c.currentVersion)
	req.Header.Set("Accept", "application/vnd.github+json")
	if c.githubToken != "" {
		req.Header.Set("Authorization", "Bearer "+c.githubToken)
	}
	client := c.httpClient
	if client == nil {
		client = &http.Client{Timeout: 60 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d for %s", resp.StatusCode, rawURL)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("response from %s exceeds %d byte limit", rawURL, maxBytes)
	}
	return data, nil
}

func (c *selfUpdateConfig) validateDownloadURL(rawURL string) error {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Host == "" {
		return fmt.Errorf("invalid download URL %q", rawURL)
	}
	if parsed.Scheme == "https" {
		return nil
	}
	// Allow plain HTTP only when tests point apiBase at a local httptest server.
	if base, err := url.Parse(c.apiBase); err == nil && base.Scheme == "http" && parsed.Scheme == "http" && parsed.Host == base.Host {
		return nil
	}
	return fmt.Errorf("refusing non-HTTPS download URL %q", rawURL)
}

func findAssetURL(assets []githubAsset, name string) string {
	for _, a := range assets {
		if a.Name == name {
			return a.BrowserDownloadURL
		}
	}
	return ""
}

func lookupChecksum(data []byte, filename string) (string, error) {
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		if fields[1] == filename {
			hash := strings.ToLower(fields[0])
			if len(hash) != 64 {
				return "", fmt.Errorf("invalid sha256 checksum for %s", filename)
			}
			if _, err := hex.DecodeString(hash); err != nil {
				return "", fmt.Errorf("invalid sha256 checksum for %s", filename)
			}
			return hash, nil
		}
	}
	return "", fmt.Errorf("checksums.txt has no entry for %s", filename)
}

func extractBinaryFromTarGz(archive []byte, wantName string) ([]byte, error) {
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
		clean := path.Clean(strings.TrimPrefix(hdr.Name, "./"))
		if clean != wantName {
			continue
		}
		if hdr.Typeflag != tar.TypeReg {
			return nil, fmt.Errorf("%q is not a regular file in archive", hdr.Name)
		}
		data, err := io.ReadAll(io.LimitReader(tr, maxBinaryBytes+1))
		if err != nil {
			return nil, err
		}
		if int64(len(data)) > maxBinaryBytes {
			return nil, fmt.Errorf("extracted %q exceeds %d byte limit", wantName, maxBinaryBytes)
		}
		return data, nil
	}
	return nil, fmt.Errorf("archive does not contain %q", wantName)
}

func replaceBinaryAtomic(targetPath string, data []byte) error {
	dir := filepath.Dir(targetPath)
	tmp, err := os.CreateTemp(dir, ".botfiles-update-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o755); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}
