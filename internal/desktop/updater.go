package desktop

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"feilian-proxy/internal/api"
)

const (
	DefaultReleaseRepo = "zbl-jerry/feilian-proxy"
	DefaultReleasesURL = "https://github.com/" + DefaultReleaseRepo + "/releases/latest"
	expectedBundleID   = "dev.feilian.proxy"
	expectedAppName    = "Feilian Proxy.app"
	expectedBinaryName = "feilian-proxy"
)

// ReleaseInfo describes an available GitHub release for Feilian Proxy.
type ReleaseInfo struct {
	Version     string `json:"version"`
	Tag         string `json:"tag"`
	Name        string `json:"name"`
	Notes       string `json:"notes"`
	HTMLURL     string `json:"htmlUrl"`
	PublishedAt string `json:"publishedAt"`
	AssetName   string `json:"assetName"`
	AssetURL    string `json:"assetUrl"`
	AssetSize   int64  `json:"assetSize"`
	ChecksumURL string `json:"checksumUrl"`
}

// UpdateProgress reports download and installation progress.
type UpdateProgress struct {
	Stage      string  // "downloading", "verifying", "extracting", "installing"
	Downloaded int64
	Total      int64
	Fraction   float64 // 0..1 when known, -1 when indeterminate
}

// Updater checks GitHub Releases for newer versions and performs verified
// in-place .app bundle updates on macOS.
type Updater struct {
	CurrentVersion string
	Repo           string
	APIBase        string
	HTTPClient     *http.Client
	AppBundlePath  string
	AllowInsecure  bool // only for unit tests with httptest.Server
}

// NewUpdater constructs an Updater for the running desktop application.
func NewUpdater() *Updater {
	exe, _ := os.Executable()
	return &Updater{
		CurrentVersion: api.Version,
		Repo:           DefaultReleaseRepo,
		APIBase:        "https://api.github.com",
		HTTPClient:     &http.Client{Timeout: 30 * time.Second},
		AppBundlePath:  detectAppBundle(exe),
	}
}

// CanSelfInstall reports whether the running binary is inside a macOS .app bundle
// that can be updated in place.
func (u *Updater) CanSelfInstall() bool {
	return runtime.GOOS == "darwin" && u.AppBundlePath != ""
}

// detectAppBundle walks up from an executable path (e.g. .../Feilian Proxy.app/Contents/MacOS/feilian-proxy)
// and returns the enclosing .app directory path, or "" if not running from a bundle.
func detectAppBundle(exePath string) string {
	if exePath == "" {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(exePath); err == nil {
		exePath = resolved
	}
	dir := filepath.Dir(exePath)
	if filepath.Base(dir) != "MacOS" {
		return ""
	}
	contents := filepath.Dir(dir)
	if filepath.Base(contents) != "Contents" {
		return ""
	}
	bundle := filepath.Dir(contents)
	if !strings.HasSuffix(bundle, ".app") {
		return ""
	}
	return bundle
}

type githubRelease struct {
	TagName     string        `json:"tag_name"`
	Name        string        `json:"name"`
	Body        string        `json:"body"`
	HTMLURL     string        `json:"html_url"`
	PublishedAt string        `json:"published_at"`
	Draft       bool          `json:"draft"`
	Prerelease  bool          `json:"prerelease"`
	Assets      []githubAsset `json:"assets"`
}

type githubAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
	Size               int64  `json:"size"`
}

// Check queries GitHub Releases for the latest stable release.
// If a newer version is available, it returns (info, true, nil).
// If already up to date, it returns (info, false, nil).
func (u *Updater) Check(ctx context.Context) (*ReleaseInfo, bool, error) {
	apiBase := strings.TrimRight(u.APIBase, "/")
	if apiBase == "" {
		apiBase = "https://api.github.com"
	}
	repo := u.Repo
	if repo == "" {
		repo = DefaultReleaseRepo
	}
	endpoint := fmt.Sprintf("%s/repos/%s/releases/latest", apiBase, repo)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "Feilian-Proxy/"+u.CurrentVersion)

	client := u.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, false, fmt.Errorf("检查更新失败：%w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, false, errors.New("未找到发布版本信息")
	}
	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests {
		return nil, false, errors.New("GitHub API 请求受限，请稍后再试")
	}
	if resp.StatusCode != http.StatusOK {
		return nil, false, fmt.Errorf("检查更新失败（HTTP %d）", resp.StatusCode)
	}

	var rel githubRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&rel); err != nil {
		return nil, false, fmt.Errorf("解析发布信息失败：%w", err)
	}
	if rel.TagName == "" {
		return nil, false, errors.New("发布信息缺少版本号")
	}

	info := &ReleaseInfo{
		Version:     normalizeVersion(rel.TagName),
		Tag:         rel.TagName,
		Name:        strings.TrimSpace(rel.Name),
		Notes:       strings.TrimSpace(rel.Body),
		HTMLURL:     rel.HTMLURL,
		PublishedAt: rel.PublishedAt,
	}
	if info.HTMLURL == "" {
		info.HTMLURL = DefaultReleasesURL
	}

	// Prefer .app.zip if available, otherwise fall back to arm64 .dmg.
	var dmgAsset, zipAsset, sumAsset *githubAsset
	for i := range rel.Assets {
		a := &rel.Assets[i]
		lower := strings.ToLower(a.Name)
		switch {
		case a.Name == "SHA256SUMS":
			sumAsset = a
		case strings.HasSuffix(lower, "-arm64.app.zip") || strings.HasSuffix(lower, "arm64.app.zip"):
			zipAsset = a
		case strings.HasSuffix(lower, "-arm64.dmg") || strings.HasSuffix(lower, "arm64.dmg"):
			dmgAsset = a
		}
	}
	chosen := zipAsset
	if chosen == nil {
		chosen = dmgAsset
	}
	if chosen != nil {
		info.AssetName = chosen.Name
		info.AssetURL = chosen.BrowserDownloadURL
		info.AssetSize = chosen.Size
	}
	if sumAsset != nil {
		info.ChecksumURL = sumAsset.BrowserDownloadURL
	}

	newer := CompareVersion(info.Version, u.CurrentVersion) > 0
	return info, newer, nil
}

// Install downloads the release asset, verifies its SHA-256 against SHA256SUMS,
// validates the extracted .app bundle, and atomically replaces AppBundlePath.
func (u *Updater) Install(ctx context.Context, rel *ReleaseInfo, onProgress func(UpdateProgress)) error {
	if rel == nil {
		return errors.New("缺少更新版本信息")
	}
	if !u.CanSelfInstall() {
		return errors.New("当前非安装包运行模式，请前往 GitHub Releases 手动下载更新")
	}
	if rel.AssetURL == "" || rel.AssetName == "" {
		return errors.New("该版本未提供适用于 Apple Silicon 的安装包")
	}
	if rel.ChecksumURL == "" {
		return errors.New("该版本缺少 SHA256SUMS 校验文件，已中止自动安装")
	}
	if err := u.validateURL(rel.AssetURL); err != nil {
		return err
	}
	if err := u.validateURL(rel.ChecksumURL); err != nil {
		return err
	}

	parentDir := filepath.Dir(u.AppBundlePath)
	if err := checkWritableDir(parentDir); err != nil {
		return fmt.Errorf("无法写入应用目录（%s），请手动下载 DMG 替换安装", parentDir)
	}

	report := func(p UpdateProgress) {
		if onProgress != nil {
			onProgress(p)
		}
	}

	// 1. Download SHA256SUMS and extract expected hash.
	report(UpdateProgress{Stage: "downloading", Fraction: 0})
	expectedHash, err := u.fetchChecksum(ctx, rel.ChecksumURL, rel.AssetName)
	if err != nil {
		return err
	}

	// 2. Download asset to temp dir while computing SHA-256.
	tmpDir, err := os.MkdirTemp("", "feilian-update-*")
	if err != nil {
		return fmt.Errorf("创建临时目录失败：%w", err)
	}
	defer os.RemoveAll(tmpDir)

	assetPath := filepath.Join(tmpDir, filepath.Base(rel.AssetName))
	actualHash, err := u.downloadFile(ctx, rel.AssetURL, assetPath, rel.AssetSize, func(done, total int64) {
		frac := -1.0
		if total > 0 {
			frac = float64(done) / float64(total)
			if frac > 1 {
				frac = 1
			}
		}
		report(UpdateProgress{Stage: "downloading", Downloaded: done, Total: total, Fraction: frac})
	})
	if err != nil {
		return err
	}

	// 3. Verify SHA-256 checksum.
	report(UpdateProgress{Stage: "verifying", Fraction: -1})
	if !strings.EqualFold(actualHash, expectedHash) {
		return errors.New("安装包 SHA-256 校验失败，文件可能已损坏或被篡改")
	}

	// 4. Extract .app bundle from .zip or .dmg.
	report(UpdateProgress{Stage: "extracting", Fraction: -1})
	stagedApp := filepath.Join(tmpDir, expectedAppName)
	lower := strings.ToLower(rel.AssetName)
	switch {
	case strings.HasSuffix(lower, ".zip"):
		if err := extractAppFromZip(ctx, assetPath, tmpDir, stagedApp); err != nil {
			return err
		}
	case strings.HasSuffix(lower, ".dmg"):
		if err := extractAppFromDMG(ctx, assetPath, tmpDir, stagedApp); err != nil {
			return err
		}
	default:
		return fmt.Errorf("不支持的安装包格式：%s", rel.AssetName)
	}

	// 5. Validate bundle structure & identifier.
	if err := validateAppBundle(stagedApp); err != nil {
		return err
	}

	// 6. Atomically replace current .app bundle with rollback on failure.
	report(UpdateProgress{Stage: "installing", Fraction: -1})
	if err := replaceAppBundle(stagedApp, u.AppBundlePath); err != nil {
		return err
	}
	return nil
}

// ScheduleRelaunch starts a detached helper that waits briefly for the current
// process to exit and release its single-instance lock, then opens the updated app.
func (u *Updater) ScheduleRelaunch() error {
	if !u.CanSelfInstall() {
		return errors.New("无法确定应用包路径")
	}
	cmd := exec.Command("/bin/sh", "-c", `sleep 0.8; open -n "$1"`, "_", u.AppBundlePath)
	return cmd.Start()
}

func (u *Updater) validateURL(raw string) error {
	parsed, err := url.Parse(raw)
	if err != nil {
		return errors.New("下载地址格式无效")
	}
	if u.AllowInsecure {
		return nil
	}
	if parsed.Scheme != "https" {
		return errors.New("仅允许通过 HTTPS 下载更新")
	}
	host := strings.ToLower(parsed.Hostname())
	allowed := host == "github.com" ||
		strings.HasSuffix(host, ".github.com") ||
		strings.HasSuffix(host, ".githubusercontent.com")
	if !allowed {
		return fmt.Errorf("不受信任的更新下载域名：%s", host)
	}
	return nil
}

func (u *Updater) downloadClient() *http.Client {
	if u.HTTPClient != nil {
		c := *u.HTTPClient
		if c.Timeout > 0 && c.Timeout < 10*time.Minute {
			c.Timeout = 10 * time.Minute
		}
		return &c
	}
	return &http.Client{Timeout: 10 * time.Minute}
}

func (u *Updater) fetchChecksum(ctx context.Context, sumURL, assetName string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, sumURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Feilian-Proxy/"+u.CurrentVersion)
	resp, err := u.downloadClient().Do(req)
	if err != nil {
		return "", fmt.Errorf("下载校验文件失败：%w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("下载校验文件失败（HTTP %d）", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", fmt.Errorf("读取校验文件失败：%w", err)
	}
	hash, err := parseSHA256Sums(string(raw), assetName)
	if err != nil {
		return "", err
	}
	return hash, nil
}

func parseSHA256Sums(content, filename string) (string, error) {
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		sum := fields[0]
		name := strings.TrimPrefix(fields[1], "*")
		if filepath.Base(name) == filename {
			if len(sum) != 64 {
				return "", errors.New("SHA256SUMS 中的校验值格式无效")
			}
			if _, err := hex.DecodeString(sum); err != nil {
				return "", errors.New("SHA256SUMS 中的校验值不是有效的十六进制")
			}
			return strings.ToLower(sum), nil
		}
	}
	return "", fmt.Errorf("SHA256SUMS 中未找到 %s 的校验值", filename)
}

func (u *Updater) downloadFile(ctx context.Context, rawURL, dst string, expectedSize int64, onProgress func(done, total int64)) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Feilian-Proxy/"+u.CurrentVersion)
	resp, err := u.downloadClient().Do(req)
	if err != nil {
		return "", fmt.Errorf("下载安装包失败：%w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("下载安装包失败（HTTP %d）", resp.StatusCode)
	}

	total := resp.ContentLength
	if total <= 0 {
		total = expectedSize
	}

	f, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return "", err
	}
	defer f.Close()

	hasher := sha256.New()
	buf := make([]byte, 64*1024)
	var downloaded int64
	var lastReport time.Time
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if _, err := f.Write(buf[:n]); err != nil {
				return "", fmt.Errorf("写入安装包失败：%w", err)
			}
			hasher.Write(buf[:n])
			downloaded += int64(n)
			if onProgress != nil && (time.Since(lastReport) >= 80*time.Millisecond || readErr == io.EOF) {
				lastReport = time.Now()
				onProgress(downloaded, total)
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return "", fmt.Errorf("下载中断：%w", readErr)
		}
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

func extractAppFromZip(ctx context.Context, zipPath, tmpDir, destApp string) error {
	unpackDir := filepath.Join(tmpDir, "unpacked")
	if err := os.MkdirAll(unpackDir, 0700); err != nil {
		return err
	}
	if out, err := exec.CommandContext(ctx, "ditto", "-xk", zipPath, unpackDir).CombinedOutput(); err != nil {
		return fmt.Errorf("解压更新包失败：%s", strings.TrimSpace(string(out)))
	}
	found, err := findAppBundle(unpackDir)
	if err != nil {
		return err
	}
	if found != destApp {
		return os.Rename(found, destApp)
	}
	return nil
}

func extractAppFromDMG(ctx context.Context, dmgPath, tmpDir, destApp string) error {
	mountDir := filepath.Join(tmpDir, "mount")
	if err := os.MkdirAll(mountDir, 0700); err != nil {
		return err
	}
	attach := exec.CommandContext(ctx, "hdiutil", "attach", "-nobrowse", "-readonly", "-mountpoint", mountDir, dmgPath)
	if out, err := attach.CombinedOutput(); err != nil {
		return fmt.Errorf("挂载 DMG 失败：%s", strings.TrimSpace(string(out)))
	}
	defer func() {
		detachCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = exec.CommandContext(detachCtx, "hdiutil", "detach", "-force", mountDir).Run()
	}()
	found, err := findAppBundle(mountDir)
	if err != nil {
		return err
	}
	if out, err := exec.CommandContext(ctx, "ditto", found, destApp).CombinedOutput(); err != nil {
		return fmt.Errorf("复制新版本应用失败：%s", strings.TrimSpace(string(out)))
	}
	return nil
}

func findAppBundle(root string) (string, error) {
	direct := filepath.Join(root, expectedAppName)
	if info, err := os.Stat(direct); err == nil && info.IsDir() {
		return direct, nil
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return "", err
	}
	for _, entry := range entries {
		if entry.IsDir() && strings.HasSuffix(entry.Name(), ".app") {
			return filepath.Join(root, entry.Name()), nil
		}
	}
	return "", errors.New("安装包中未找到 Feilian Proxy.app")
}

func validateAppBundle(appPath string) error {
	exePath := filepath.Join(appPath, "Contents", "MacOS", expectedBinaryName)
	info, err := os.Stat(exePath)
	if err != nil || info.IsDir() || info.Mode()&0111 == 0 {
		return errors.New("更新包缺少可执行文件，已取消安装")
	}
	plistPath := filepath.Join(appPath, "Contents", "Info.plist")
	raw, err := os.ReadFile(plistPath)
	if err != nil {
		return errors.New("更新包缺少 Info.plist，已取消安装")
	}
	if !strings.Contains(string(raw), expectedBundleID) {
		return errors.New("更新包的 Bundle Identifier 不匹配，已取消安装")
	}
	return nil
}

func checkWritableDir(dir string) error {
	f, err := os.CreateTemp(dir, ".feilian-update-probe-*")
	if err != nil {
		return err
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return nil
}

func replaceAppBundle(stagedApp, targetApp string) error {
	parent := filepath.Dir(targetApp)
	newCopy := filepath.Join(parent, fmt.Sprintf(".feilian-proxy-new-%d.app", os.Getpid()))
	backup := filepath.Join(parent, fmt.Sprintf(".feilian-proxy-backup-%d.app", os.Getpid()))
	_ = os.RemoveAll(newCopy)
	_ = os.RemoveAll(backup)

	// Stage inside the same filesystem as targetApp so os.Rename is atomic.
	if out, err := exec.Command("ditto", stagedApp, newCopy).CombinedOutput(); err != nil {
		_ = os.RemoveAll(newCopy)
		return fmt.Errorf("准备新版本应用失败：%s", strings.TrimSpace(string(out)))
	}
	// Best-effort clear quarantine attribute on freshly staged copy.
	_ = exec.Command("xattr", "-dr", "com.apple.quarantine", newCopy).Run()

	if err := os.Rename(targetApp, backup); err != nil {
		_ = os.RemoveAll(newCopy)
		return fmt.Errorf("备份当前应用失败：%w", err)
	}
	if err := os.Rename(newCopy, targetApp); err != nil {
		_ = os.Rename(backup, targetApp)
		_ = os.RemoveAll(newCopy)
		return fmt.Errorf("替换应用失败（已回滚）：%w", err)
	}
	_ = os.RemoveAll(backup)
	return nil
}

func normalizeVersion(v string) string {
	return strings.TrimPrefix(strings.TrimSpace(v), "v")
}

// CompareVersion compares two semantic versions (with optional "v" prefix and
// prerelease suffix). Returns 1 if a > b, -1 if a < b, 0 if equal.
func CompareVersion(a, b string) int {
	aCore, aPre := splitVersion(normalizeVersion(a))
	bCore, bPre := splitVersion(normalizeVersion(b))
	for i := 0; i < 3; i++ {
		if aCore[i] > bCore[i] {
			return 1
		}
		if aCore[i] < bCore[i] {
			return -1
		}
	}
	// Same major.minor.patch: stable release > prerelease.
	if aPre == "" && bPre != "" {
		return 1
	}
	if aPre != "" && bPre == "" {
		return -1
	}
	return strings.Compare(aPre, bPre)
}

func splitVersion(v string) ([3]int, string) {
	var core [3]int
	var pre string
	if idx := strings.IndexAny(v, "-+"); idx >= 0 {
		if v[idx] == '-' {
			pre = v[idx+1:]
		}
		v = v[:idx]
	}
	parts := strings.Split(v, ".")
	for i := 0; i < len(parts) && i < 3; i++ {
		n, err := strconv.Atoi(parts[i])
		if err == nil && n >= 0 {
			core[i] = n
		}
	}
	return core, pre
}
