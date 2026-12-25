package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	releaseOwner         = "sdougbrown"
	releaseRepo          = "botfiles"
	defaultGitHubAPIBase = "https://api.github.com"
	miseToolSpec         = "github:sdougbrown/botfiles"

	maxMetadataBytes            = 1 << 20   // 1 MiB
	maxChecksumBytes            = 256 << 10 // 256 KiB
	maxArchiveBytes             = 64 << 20  // 64 MiB
	maxArchiveDecompressedBytes = 256 << 20 // 256 MiB
	maxBinaryBytes              = 64 << 20  // 64 MiB
	maxHTTPRedirects            = 10
)

var allowedReleaseHosts = map[string]bool{
	"api.github.com":                       true,
	"github.com":                           true,
	"objects.githubusercontent.com":        true,
	"release-assets.githubusercontent.com": true,
	"uploads.github.com":                   true,
}

type installMethod int

const (
	installStandalone installMethod = iota
	installMise
	installHomebrewCask
	installHomebrewFormula
	installSystemPackage
)

func (m installMethod) String() string {
	switch m {
	case installMise:
		return "mise"
	case installHomebrewCask:
		return "homebrew-cask"
	case installHomebrewFormula:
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
	realExe, err := filepath.EvalSymlinks(exe)
	if err != nil {
		return nil, fmt.Errorf("resolve executable %s: %w", exe, err)
	}
	token := strings.TrimSpace(os.Getenv("GITHUB_TOKEN"))
	if token == "" {
		token = strings.TrimSpace(os.Getenv("GH_TOKEN"))
	}
	return &selfUpdateConfig{
		currentVersion: version,
		exePath:        realExe,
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

type selfUpdateFlags struct {
	targetRaw string
	checkOnly bool
	dryRun    bool
}

func newSelfUpdateFlagSet(stderr io.Writer) (*flag.FlagSet, *selfUpdateFlags) {
	f := &selfUpdateFlags{}
	fs := flagSet("self-update", stderr)
	fs.StringVar(&f.targetRaw, "version", "latest", "target version (e.g. 0.3.0, v0.3.0, or latest)")
	fs.BoolVar(&f.checkOnly, "check", false, "check whether a newer version is available without modifying anything")
	fs.BoolVar(&f.dryRun, "dry-run", false, "report how the upgrade would run without modifying anything")
	fs.Usage = func() {
		fmt.Fprintf(stderr, "Usage: botfiles self-update [flags]\n\n")
		fs.PrintDefaults()
	}
	return fs, f
}

func runSelfUpdateWithConfig(args []string, cfg *selfUpdateConfig, stdout, stderr io.Writer) error {
	fs, f := newSelfUpdateFlagSet(stderr)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return exitf(2, "self-update: unexpected argument %q", fs.Arg(0))
	}

	target, err := normalizeTargetVersion(f.targetRaw)
	if err != nil {
		return exitf(2, "self-update: %v", err)
	}

	method := detectInstallMethod(cfg.exePath, cfg.miseDataDir)

	if f.checkOnly {
		rel, err := cfg.fetchRelease(target)
		if err != nil {
			return fmt.Errorf("self-update: %w", err)
		}
		switch evaluateRelease(cfg.currentVersion, target, rel) {
		case verdictUpToDate:
			fmt.Fprintf(stdout, "botfiles %s is up to date (installed via %s)\n", cfg.currentVersion, method)
		case verdictNewerLocal:
			fmt.Fprintf(stdout, "botfiles %s is newer than latest release %s (installed via %s)\n", cfg.currentVersion, rel.TagName, method)
		default:
			fmt.Fprintf(stdout, "botfiles %s -> %s available (installed via %s)\n", cfg.currentVersion, rel.TagName, method)
		}
		return nil
	}

	dryRun := f.dryRun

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

	case installHomebrewCask, installHomebrewFormula:
		if target != "latest" {
			return fmt.Errorf("self-update: botfiles is installed via Homebrew; Homebrew upgrades only support latest (omit --version)")
		}
		cmdArgs := []string{"upgrade", "botfiles"}
		if method == installHomebrewCask {
			cmdArgs = []string{"upgrade", "--cask", "botfiles"}
		}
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
	if strings.Contains(slashed, "/Caskroom/botfiles/") {
		return installHomebrewCask
	}
	if strings.Contains(slashed, "/Cellar/botfiles/") {
		return installHomebrewFormula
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
	if v == "" || strings.EqualFold(v, "latest") {
		return "latest", nil
	}
	trimmed := strings.TrimPrefix(strings.TrimPrefix(v, "v"), "V")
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
	na := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(a), "v"), "V")
	nb := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(b), "v"), "V")
	return na == nb
}

// isNewerSemver reports whether a is strictly greater than b when both parse
// as plain MAJOR.MINOR.PATCH release versions. Prerelease or non-semver tags
// return false so explicit pins or prereleases still proceed.
func isNewerSemver(a, b string) bool {
	pa, okA := parseCoreSemver(a)
	pb, okB := parseCoreSemver(b)
	if !okA || !okB {
		return false
	}
	for i := range pa {
		if pa[i] != pb[i] {
			return pa[i] > pb[i]
		}
	}
	return false
}

func parseCoreSemver(raw string) ([3]int, bool) {
	var out [3]int
	v := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(raw), "v"), "V")
	if strings.ContainsAny(v, "-+") {
		return out, false
	}
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return out, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return out, false
		}
		out[i] = n
	}
	return out, true
}

type releaseVerdict int

const (
	verdictUpdateAvailable releaseVerdict = iota
	verdictUpToDate
	verdictNewerLocal
)

// evaluateRelease classifies a fetched release against the running version and
// requested target so --check and updateStandalone enforce identical rules.
func evaluateRelease(current, target string, rel *githubRelease) releaseVerdict {
	if sameVersion(current, rel.TagName) {
		return verdictUpToDate
	}
	if target == "latest" && isNewerSemver(current, rel.TagName) {
		return verdictNewerLocal
	}
	return verdictUpdateAvailable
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
	data, err := c.httpGet(endpoint, maxMetadataBytes, true)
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
	switch evaluateRelease(c.currentVersion, target, rel) {
	case verdictUpToDate:
		fmt.Fprintf(stdout, "botfiles %s is already up to date\n", c.currentVersion)
		return nil
	case verdictNewerLocal:
		fmt.Fprintf(stdout, "botfiles %s is newer than latest release %s; pass --version %s to downgrade\n", c.currentVersion, rel.TagName, rel.TagName)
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

	checksumData, err := c.httpGet(checksumsURL, maxChecksumBytes, false)
	if err != nil {
		return fmt.Errorf("self-update: download checksums.txt: %w", err)
	}
	wantHash, err := lookupChecksum(checksumData, archiveName)
	if err != nil {
		return fmt.Errorf("self-update: %w", err)
	}

	archiveData, err := c.httpGet(archiveURL, maxArchiveBytes, false)
	if err != nil {
		return fmt.Errorf("self-update: download %s: %w", archiveName, err)
	}
	// Verify archive download integrity against checksums.txt published in the
	// same release (guards against transport corruption, not release signing).
	sum := sha256.Sum256(archiveData)
	gotHash := hex.EncodeToString(sum[:])
	if gotHash != wantHash {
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

func (c *selfUpdateConfig) httpGet(rawURL string, maxBytes int64, isGitHubAPI bool) ([]byte, error) {
	if err := c.validateDownloadURL(rawURL); err != nil {
		return nil, err
	}
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "botfiles/"+c.currentVersion)
	if isGitHubAPI {
		req.Header.Set("Accept", "application/vnd.github+json")
		if c.githubToken != "" {
			req.Header.Set("Authorization", "Bearer "+c.githubToken)
		}
	}

	baseClient := c.httpClient
	if baseClient == nil {
		baseClient = &http.Client{Timeout: 60 * time.Second}
	}
	client := *baseClient
	client.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if len(via) >= maxHTTPRedirects {
			return fmt.Errorf("stopped after %d redirects", maxHTTPRedirects)
		}
		if err := c.validateDownloadURL(next.URL.String()); err != nil {
			return err
		}
		// Never forward bearer credentials across redirects.
		next.Header.Del("Authorization")
		return nil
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
	host := strings.ToLower(parsed.Hostname())
	if parsed.Scheme == "https" {
		if allowedReleaseHosts[host] {
			return nil
		}
		// Allow an explicitly configured HTTPS test server matching apiBase.
		if base, err := url.Parse(c.apiBase); err == nil && base.Scheme == "https" && parsed.Host == base.Host && isLoopbackHost(host) {
			return nil
		}
		return fmt.Errorf("refusing download from untrusted host %q", parsed.Host)
	}
	// Allow plain HTTP only for loopback test servers matching apiBase.
	if base, err := url.Parse(c.apiBase); err == nil && base.Scheme == "http" && parsed.Scheme == "http" && parsed.Host == base.Host && isLoopbackHost(host) {
		return nil
	}
	return fmt.Errorf("refusing non-HTTPS download URL %q", rawURL)
}

func isLoopbackHost(host string) bool {
	return host == "127.0.0.1" || host == "localhost" || host == "::1"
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
		name := strings.TrimPrefix(fields[1], "*")
		if name == filename {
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

	tr := tar.NewReader(io.LimitReader(gz, maxArchiveDecompressedBytes))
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
		if len(data) == 0 {
			return nil, fmt.Errorf("extracted %q is empty", wantName)
		}
		return data, nil
	}
	return nil, fmt.Errorf("archive does not contain %q", wantName)
}

func replaceBinaryAtomic(targetPath string, data []byte) error {
	perm := os.FileMode(0o755)
	if info, err := os.Stat(targetPath); err == nil {
		perm = info.Mode().Perm() | 0o700
	}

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
	if err := tmp.Chmod(perm); err != nil {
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
