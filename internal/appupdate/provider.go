package appupdate

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/Masterminds/semver/v3"
)

const (
	updateRepository   = "glwlg/Ariadne"
	updateStagePrefix  = "fancun-update-"
	staleUpdateMaxAge  = 24 * time.Hour
)

type State string

const (
	StateUnconfigured State = "unconfigured"
	StateIdle         State = "idle"
	StateChecking     State = "checking"
	StateAvailable    State = "available"
	StateUpToDate     State = "up_to_date"
	StateDownloading  State = "downloading"
	StateVerifying    State = "verifying"
	StateInstalling   State = "installing"
	StateReady        State = "ready"
)

type Verification struct {
	DigestAlgo string
	Digest     []byte
}

type Artifact struct {
	Filename string
	Filetype string
	URL      string
}

type Release struct {
	Version      string
	Name         string
	Notes        string
	Verification *Verification
	Artifact     Artifact
}

type CheckRequest struct {
	Platform string
	Arch     string
}

type ReleaseAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

type githubReleasePayload struct {
	TagName    string         `json:"tag_name"`
	Name       string         `json:"name"`
	Body       string         `json:"body"`
	Draft      bool           `json:"draft"`
	Prerelease bool           `json:"prerelease"`
	Assets     []ReleaseAsset `json:"assets"`
}

func Configure(currentVersion string, preparations ...func() error) (*Service, error) {
	cleanupStaleUpdateDirs(os.TempDir(), staleUpdateMaxAge, "")
	newService := func(updaterClient updaterClient) *Service {
		service := NewServiceWithPreparation(currentVersion, updaterClient, launchInstaller, nil)
		if len(preparations) > 0 {
			service.prepare = preparations[0]
		}
		return service
	}
	if !updateVersionEnabled(currentVersion) {
		return newService(nil), nil
	}
	client, err := newGitHubUpdater(currentVersion, updateRepository, nil)
	if err != nil {
		return newService(nil), err
	}
	return newService(client), nil
}

func setupAssetMatcher(request CheckRequest, assets []ReleaseAsset) int {
	if !strings.EqualFold(strings.TrimSpace(request.Platform), "windows") {
		return -1
	}
	arch := strings.ToLower(strings.TrimSpace(request.Arch))
	if arch != "amd64" && arch != "x64" && arch != "x86_64" {
		return -1
	}
	for index, asset := range assets {
		if isSetupArtifact(asset.Name) {
			return index
		}
	}
	return -1
}

type githubUpdater struct {
	mu             sync.RWMutex
	currentVersion string
	currentSemver  *semver.Version
	repository     string
	apiBaseURL     string
	prerelease     bool
	httpClient     *http.Client
	state          State
	pending        *Release
	downloadedPath string
}

func newGitHubUpdater(currentVersion string, repository string, httpClient *http.Client) (*githubUpdater, error) {
	clean := strings.TrimPrefix(strings.TrimSpace(currentVersion), "v")
	parsed, err := semver.StrictNewVersion(clean)
	if err != nil {
		return nil, fmt.Errorf("invalid current version %q: %w", currentVersion, err)
	}
	if httpClient == nil {
		httpClient = &http.Client{}
	}
	return &githubUpdater{
		currentVersion: clean,
		currentSemver:  parsed,
		repository:     strings.TrimSpace(repository),
		apiBaseURL:     "https://api.github.com",
		prerelease:     strings.Contains(clean, "-"),
		httpClient:     httpClient,
		state:          StateIdle,
	}, nil
}

func (u *githubUpdater) CurrentVersion() string {
	return u.currentVersion
}

func (u *githubUpdater) State() State {
	u.mu.RLock()
	defer u.mu.RUnlock()
	return u.state
}

func (u *githubUpdater) DownloadedPath() string {
	u.mu.RLock()
	defer u.mu.RUnlock()
	return u.downloadedPath
}

func (u *githubUpdater) setState(next State) {
	u.mu.Lock()
	u.state = next
	u.mu.Unlock()
}

func (u *githubUpdater) Check(ctx context.Context) (*Release, error) {
	u.setState(StateChecking)
	releases, err := u.fetchReleases(ctx)
	if err != nil {
		u.setState(StateIdle)
		return nil, err
	}

	var bestPayload *githubReleasePayload
	var bestVersion *semver.Version
	for i := range releases {
		item := &releases[i]
		if item.Draft {
			continue
		}
		if item.Prerelease && !u.prerelease {
			continue
		}
		candidateVer, err := semver.StrictNewVersion(strings.TrimPrefix(strings.TrimSpace(item.TagName), "v"))
		if err != nil || !candidateVer.GreaterThan(u.currentSemver) {
			continue
		}
		if bestVersion == nil || candidateVer.GreaterThan(bestVersion) {
			bestVersion = candidateVer
			bestPayload = item
		}
	}

	if bestPayload == nil || bestVersion == nil {
		u.mu.Lock()
		u.pending = nil
		u.state = StateUpToDate
		u.mu.Unlock()
		return nil, nil
	}

	idx := setupAssetMatcher(CheckRequest{Platform: runtime.GOOS, Arch: runtime.GOARCH}, bestPayload.Assets)
	if idx < 0 {
		u.setState(StateIdle)
		return nil, fmt.Errorf("release %s does not include a matching Windows installer", bestVersion.String())
	}
	asset := bestPayload.Assets[idx]
	digest, err := u.fetchExpectedSHA256(ctx, bestPayload.Assets, asset.Name)
	if err != nil {
		u.setState(StateIdle)
		return nil, err
	}

	rel := &Release{
		Version: bestVersion.String(),
		Name:    strings.TrimSpace(bestPayload.Name),
		Notes:   bestPayload.Body,
		Artifact: Artifact{
			Filename: asset.Name,
			Filetype: strings.TrimPrefix(strings.ToLower(filepath.Ext(asset.Name)), "."),
			URL:      asset.BrowserDownloadURL,
		},
	}
	if len(digest) == 32 {
		rel.Verification = &Verification{DigestAlgo: "sha256", Digest: digest}
	}

	u.mu.Lock()
	u.pending = rel
	u.state = StateAvailable
	u.mu.Unlock()
	return rel, nil
}

func (u *githubUpdater) DownloadAndInstall(ctx context.Context) error {
	u.mu.RLock()
	rel := u.pending
	u.mu.RUnlock()
	if rel == nil || strings.TrimSpace(rel.Artifact.URL) == "" {
		return fmt.Errorf("no pending update release to download")
	}
	if !hasSHA256Verification(rel) {
		return fmt.Errorf("missing SHA-256 verification digest")
	}

	u.setState(StateDownloading)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rel.Artifact.URL, nil)
	if err != nil {
		u.setState(StateAvailable)
		return err
	}
	req.Header.Set("User-Agent", "Fancun-Updater/"+u.currentVersion)
	resp, err := u.httpClient.Do(req)
	if err != nil {
		u.setState(StateAvailable)
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		u.setState(StateAvailable)
		return fmt.Errorf("download installer HTTP %d", resp.StatusCode)
	}

	u.mu.RLock()
	prevDownloaded := u.downloadedPath
	u.mu.RUnlock()
	if prevDir := filepath.Dir(strings.TrimSpace(prevDownloaded)); prevDownloaded != "" && strings.HasPrefix(filepath.Base(prevDir), updateStagePrefix) {
		_ = os.RemoveAll(prevDir)
	}
	cleanupStaleUpdateDirs(os.TempDir(), staleUpdateMaxAge, "")

	stageDir, err := os.MkdirTemp("", updateStagePrefix+"*")
	if err != nil {
		u.setState(StateAvailable)
		return err
	}
	destPath := filepath.Join(stageDir, filepath.Base(rel.Artifact.Filename))
	file, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		_ = os.RemoveAll(stageDir)
		u.setState(StateAvailable)
		return err
	}
	hasher := sha256.New()
	_, copyErr := io.Copy(io.MultiWriter(file, hasher), resp.Body)
	closeErr := file.Close()
	if copyErr != nil {
		_ = os.RemoveAll(stageDir)
		u.setState(StateAvailable)
		return copyErr
	}
	if closeErr != nil {
		_ = os.RemoveAll(stageDir)
		u.setState(StateAvailable)
		return closeErr
	}

	u.setState(StateVerifying)
	actual := hasher.Sum(nil)
	if hex.EncodeToString(actual) != hex.EncodeToString(rel.Verification.Digest) {
		_ = os.RemoveAll(stageDir)
		u.setState(StateAvailable)
		return fmt.Errorf("SHA-256 checksum mismatch for %s", rel.Artifact.Filename)
	}

	u.mu.Lock()
	u.downloadedPath = destPath
	u.state = StateReady
	u.mu.Unlock()
	return nil
}

func (u *githubUpdater) fetchReleases(ctx context.Context) ([]githubReleasePayload, error) {
	endpoint := strings.TrimRight(u.apiBaseURL, "/") + "/repos/" + u.repository + "/releases?per_page=10"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "Fancun-Updater/"+u.currentVersion)
	resp, err := u.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub releases API returned HTTP %d", resp.StatusCode)
	}
	var releases []githubReleasePayload
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&releases); err != nil {
		return nil, err
	}
	return releases, nil
}

func (u *githubUpdater) fetchExpectedSHA256(ctx context.Context, assets []ReleaseAsset, targetName string) ([]byte, error) {
	checksumURL := ""
	for _, asset := range assets {
		if strings.EqualFold(strings.TrimSpace(asset.Name), "SHA256SUMS") {
			checksumURL = strings.TrimSpace(asset.BrowserDownloadURL)
			break
		}
	}
	if checksumURL == "" {
		return nil, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, checksumURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Fancun-Updater/"+u.currentVersion)
	resp, err := u.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download SHA256SUMS returned HTTP %d", resp.StatusCode)
	}
	return parseSHA256Sums(io.LimitReader(resp.Body, 1<<20), targetName)
}

func parseSHA256Sums(r io.Reader, targetName string) ([]byte, error) {
	targetBase := strings.ToLower(strings.TrimSpace(filepath.Base(targetName)))
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		digestHex := strings.TrimSpace(fields[0])
		name := strings.TrimPrefix(strings.TrimSpace(fields[len(fields)-1]), "*")
		if strings.ToLower(filepath.Base(name)) == targetBase {
			raw, err := hex.DecodeString(digestHex)
			if err != nil || len(raw) != 32 {
				return nil, fmt.Errorf("invalid SHA-256 entry for %s", targetName)
			}
			return raw, nil
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return nil, nil
}

func cleanupStaleUpdateDirs(baseDir string, maxAge time.Duration, keepDir string) {
	baseDir = strings.TrimSpace(baseDir)
	if baseDir == "" {
		return
	}
	entries, err := os.ReadDir(baseDir)
	if err != nil {
		return
	}
	keepClean := ""
	if strings.TrimSpace(keepDir) != "" {
		keepClean = filepath.Clean(keepDir)
	}
	cutoff := time.Now().Add(-maxAge)
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), updateStagePrefix) {
			continue
		}
		full := filepath.Join(baseDir, entry.Name())
		if keepClean != "" && strings.EqualFold(filepath.Clean(full), keepClean) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		if maxAge <= 0 || info.ModTime().Before(cutoff) {
			_ = os.RemoveAll(full)
		}
	}
}
