package appupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// InstallStatus 表示应用内更新的当前阶段与下载进度。
type InstallStatus struct {
	State      string `json:"state"`
	Message    string `json:"message,omitempty"`
	Version    string `json:"version,omitempty"`
	Downloaded int64  `json:"downloaded,omitempty"`
	Total      int64  `json:"total,omitempty"`
	Percent    int    `json:"percent,omitempty"`
	Error      string `json:"error,omitempty"`
}

// AppInfo 返回关于与运行环境信息。
type AppInfo struct {
	Name           string `json:"name"`
	Version        string `json:"version"`
	RepoURL        string `json:"repoUrl"`
	ReleasesURL    string `json:"releasesUrl"`
	Desktop        bool   `json:"desktop"`
	OS             string `json:"os"`
	Arch           string `json:"arch"`
	CanInAppUpdate bool   `json:"canInAppUpdate"`
	BundleReason   string `json:"bundleReason,omitempty"`
}

// Manager 负责协调版本检查与 macOS 应用内下载安装重启。
type Manager struct {
	client       *Client
	desktop      bool
	quitFunc     func()
	downloadHTTP *http.Client

	mu     sync.RWMutex
	active bool
	status InstallStatus
}

// ManagerOptions 配置更新管理器。
type ManagerOptions struct {
	Version  string
	Desktop  bool
	QuitFunc func()
	Client   *Client
}

// NewManager 创建更新管理器实例。
func NewManager(opts ManagerOptions) *Manager {
	c := opts.Client
	if c == nil {
		c = NewClient(opts.Version)
	}
	return &Manager{
		client:   c,
		desktop:  opts.Desktop,
		quitFunc: opts.QuitFunc,
		downloadHTTP: &http.Client{
			Timeout: 10 * time.Minute,
		},
		status: InstallStatus{State: "idle"},
	}
}

// Info 返回应用元数据及当前环境是否支持应用内自动更新。
func (m *Manager) Info() AppInfo {
	canUpdate, reason := m.canInAppUpdate()
	goos := m.client.OS
	if goos == "" {
		goos = runtime.GOOS
	}
	goarch := m.client.Arch
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	return AppInfo{
		Name:           AppName,
		Version:        m.client.CurrentVersion,
		RepoURL:        RepoURL,
		ReleasesURL:    ReleasesURL,
		Desktop:        m.desktop,
		OS:             goos,
		Arch:           goarch,
		CanInAppUpdate: canUpdate,
		BundleReason:   reason,
	}
}

// Check 检查 GitHub Releases 最新版本。
func (m *Manager) Check(ctx context.Context) (*CheckResult, error) {
	res, err := m.client.Check(ctx)
	if err != nil {
		return nil, err
	}
	canUpdate, _ := m.canInAppUpdate()
	res.CanInAppUpdate = canUpdate && strings.HasSuffix(strings.ToLower(res.AssetName), ".zip") && res.AssetURL != ""
	return res, nil
}

// Status 返回最近一次应用内更新任务的状态快照。
func (m *Manager) Status() InstallStatus {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.status
}

func (m *Manager) setStatus(st InstallStatus) {
	m.mu.Lock()
	m.status = st
	m.mu.Unlock()
}

func (m *Manager) fail(version, msg string) {
	m.mu.Lock()
	m.active = false
	m.status = InstallStatus{
		State:   "error",
		Version: version,
		Message: msg,
		Error:   msg,
	}
	m.mu.Unlock()
}

// StartInstall 在后台启动应用内下载、校验、替换与重启流程（macOS 桌面端）。
func (m *Manager) StartInstall(ctx context.Context) error {
	canUpdate, reason := m.canInAppUpdate()
	if !canUpdate {
		if reason != "" {
			return errors.New(reason)
		}
		return errors.New("当前平台不支持应用内自动更新，请前往 GitHub Releases 手动下载")
	}

	m.mu.Lock()
	if m.active {
		m.mu.Unlock()
		return errors.New("已有更新任务正在进行中")
	}
	m.active = true
	m.status = InstallStatus{State: "checking", Message: "正在获取最新版本信息…"}
	m.mu.Unlock()

	go m.runInstall(ctx)
	return nil
}

func (m *Manager) runInstall(parentCtx context.Context) {
	checkCtx, cancel := context.WithTimeout(parentCtx, 30*time.Second)
	res, err := m.Check(checkCtx)
	cancel()
	if err != nil {
		m.fail("", "检查更新失败："+err.Error())
		return
	}
	if !res.HasUpdate && !res.IsDev {
		m.fail(res.LatestVersion, "当前已是最新版本")
		return
	}
	if res.AssetURL == "" || !strings.HasSuffix(strings.ToLower(res.AssetName), ".zip") {
		m.fail(res.LatestVersion, "未找到适用于当前 macOS 架构的 .zip 安装包")
		return
	}
	if !m.client.AllowedDownloadURL(res.AssetURL) {
		m.fail(res.LatestVersion, "更新包下载地址不受信任")
		return
	}

	tmpDir, err := os.MkdirTemp("", "tomato-reader-update-*")
	if err != nil {
		m.fail(res.LatestVersion, "创建临时目录失败："+err.Error())
		return
	}

	zipPath := filepath.Join(tmpDir, filepath.Base(res.AssetName))
	dlCtx, dlCancel := context.WithTimeout(parentCtx, 10*time.Minute)
	digest, err := m.downloadFile(dlCtx, res.AssetURL, zipPath, res.LatestVersion, res.AssetSize)
	dlCancel()
	if err != nil {
		_ = os.RemoveAll(tmpDir)
		m.fail(res.LatestVersion, "下载更新包失败："+err.Error())
		return
	}

	if res.ChecksumURL != "" && m.client.AllowedDownloadURL(res.ChecksumURL) {
		m.setStatus(InstallStatus{
			State:   "verifying",
			Version: res.LatestVersion,
			Message: "正在校验安装包完整性…",
			Percent: 100,
		})
		vCtx, vCancel := context.WithTimeout(parentCtx, 30*time.Second)
		err := m.verifyChecksum(vCtx, res.ChecksumURL, res.AssetName, digest)
		vCancel()
		if err != nil {
			_ = os.RemoveAll(tmpDir)
			m.fail(res.LatestVersion, "安装包校验失败："+err.Error())
			return
		}
	}

	if err := m.applyPlatformUpdate(parentCtx, res.LatestVersion, zipPath, tmpDir); err != nil {
		_ = os.RemoveAll(tmpDir)
		m.fail(res.LatestVersion, err.Error())
		return
	}
}

func (m *Manager) downloadFile(ctx context.Context, rawURL, dstPath, version string, expectedSize int64) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", fmt.Sprintf("%s/%s", RepoName, m.client.CurrentVersion))

	hc := m.downloadHTTP
	if hc == nil {
		hc = &http.Client{Timeout: 10 * time.Minute}
	}
	hcCopy := *hc
	hcCopy.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("重定向次数过多")
		}
		if !m.client.AllowedDownloadURL(r.URL.String()) {
			return fmt.Errorf("拒绝跳转到非受信任域名: %s", r.URL.Hostname())
		}
		return nil
	}

	resp, err := hcCopy.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("下载服务返回状态 %d", resp.StatusCode)
	}

	total := resp.ContentLength
	if total <= 0 {
		total = expectedSize
	}

	f, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return "", err
	}
	defer f.Close()

	hasher := sha256.New()
	buf := make([]byte, 64*1024)
	var downloaded int64
	lastReport := time.Time{}

	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				return "", werr
			}
			_, _ = hasher.Write(buf[:n])
			downloaded += int64(n)
			if time.Since(lastReport) >= 150*time.Millisecond || rerr == io.EOF {
				pct := 0
				if total > 0 {
					pct = int(downloaded * 100 / total)
					if pct > 100 {
						pct = 100
					}
				}
				m.setStatus(InstallStatus{
					State:      "downloading",
					Version:    version,
					Message:    fmt.Sprintf("正在下载 %s…", version),
					Downloaded: downloaded,
					Total:      total,
					Percent:    pct,
				})
				lastReport = time.Now()
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return "", rerr
		}
	}
	if err := f.Sync(); err != nil {
		return "", err
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

func (m *Manager) verifyChecksum(ctx context.Context, checksumURL, assetName, actualHex string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, checksumURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", fmt.Sprintf("%s/%s", RepoName, m.client.CurrentVersion))
	hc := m.client.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: 20 * time.Second}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("校验文件返回状态 %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		return err
	}
	expected := ParseSHA256Sums(string(raw), assetName)
	if expected == "" {
		return nil
	}
	if !strings.EqualFold(expected, actualHex) {
		return fmt.Errorf("SHA256 不匹配（期望 %s，实际 %s）", expected[:12], actualHex[:12])
	}
	return nil
}
