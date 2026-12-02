package appupdate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"runtime"
	"strings"
	"time"
)

// ErrNoRelease 表示目标仓库还没有发布任何正式 Release。
var ErrNoRelease = errors.New("当前仓库尚未发布正式版本")

// ReleaseAsset 表示 GitHub Release 中的单个附件。
type ReleaseAsset struct {
	Name        string `json:"name"`
	DownloadURL string `json:"browser_download_url"`
	Size        int64  `json:"size"`
}

// ReleaseInfo 对应 GitHub Releases API 返回的关键字段。
type ReleaseInfo struct {
	TagName     string         `json:"tag_name"`
	Name        string         `json:"name"`
	Body        string         `json:"body"`
	HTMLURL     string         `json:"html_url"`
	PublishedAt string         `json:"published_at"`
	Prerelease  bool           `json:"prerelease"`
	Assets      []ReleaseAsset `json:"assets"`
}

// CheckResult 返回给前端与安装器的版本检查结果。
type CheckResult struct {
	CurrentVersion string `json:"currentVersion"`
	LatestVersion  string `json:"latestVersion"`
	ReleaseName    string `json:"releaseName"`
	ReleaseNotes   string `json:"releaseNotes"`
	ReleaseURL     string `json:"releaseUrl"`
	PublishedAt    string `json:"publishedAt"`
	AssetName      string `json:"assetName,omitempty"`
	AssetURL       string `json:"assetUrl,omitempty"`
	AssetSize      int64  `json:"assetSize,omitempty"`
	ChecksumURL    string `json:"-"`
	HasUpdate      bool   `json:"hasUpdate"`
	IsDev          bool   `json:"isDev"`
	CanInAppUpdate bool   `json:"canInAppUpdate"`
	OS             string `json:"os"`
	Arch           string `json:"arch"`
}

// Client 负责查询 GitHub Releases 并匹配当前平台资产。
type Client struct {
	APIBase               string
	Owner                 string
	Repo                  string
	CurrentVersion        string
	OS                    string
	Arch                  string
	HTTPClient            *http.Client
	AllowInsecureDownload bool
}

// NewClient 创建默认指向本仓库 GitHub Releases 的更新检查客户端。
func NewClient(currentVersion string) *Client {
	if strings.TrimSpace(currentVersion) == "" {
		currentVersion = Version
	}
	return &Client{
		APIBase:        "https://api.github.com",
		Owner:          RepoOwner,
		Repo:           RepoName,
		CurrentVersion: currentVersion,
		OS:             runtime.GOOS,
		Arch:           runtime.GOARCH,
		HTTPClient:     &http.Client{Timeout: 20 * time.Second},
	}
}

// FetchLatest 从 GitHub Releases 获取最新正式版本元数据。
func (c *Client) FetchLatest(ctx context.Context) (*ReleaseInfo, error) {
	base := strings.TrimRight(c.APIBase, "/")
	if base == "" {
		base = "https://api.github.com"
	}
	endpoint := fmt.Sprintf("%s/repos/%s/%s/releases/latest", base, c.Owner, c.Repo)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", fmt.Sprintf("%s/%s", RepoName, c.CurrentVersion))

	hc := c.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: 20 * time.Second}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("连接 GitHub Releases 失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, ErrNoRelease
	}
	if resp.StatusCode == http.StatusForbidden && resp.Header.Get("X-RateLimit-Remaining") == "0" {
		return nil, errors.New("GitHub API 请求频率受限，请稍后再试")
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("GitHub 返回状态 %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var rel ReleaseInfo
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&rel); err != nil {
		return nil, fmt.Errorf("解析 Release 数据失败: %w", err)
	}
	return &rel, nil
}

// Check 检查当前版本与 GitHub 最新正式版本的差异，并匹配对应平台安装包。
func (c *Client) Check(ctx context.Context) (*CheckResult, error) {
	rel, err := c.FetchLatest(ctx)
	if err != nil {
		return nil, err
	}
	goos := c.OS
	if goos == "" {
		goos = runtime.GOOS
	}
	goarch := c.Arch
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	res := &CheckResult{
		CurrentVersion: c.CurrentVersion,
		LatestVersion:  rel.TagName,
		ReleaseName:    rel.Name,
		ReleaseNotes:   strings.TrimSpace(rel.Body),
		ReleaseURL:     rel.HTMLURL,
		PublishedAt:    rel.PublishedAt,
		HasUpdate:      IsUpdateAvailable(c.CurrentVersion, rel.TagName),
		IsDev:          IsDevVersion(c.CurrentVersion),
		OS:             goos,
		Arch:           goarch,
	}
	if res.ReleaseURL == "" {
		res.ReleaseURL = ReleasesURL
	}
	if asset, ok := MatchAsset(rel.Assets, goos, goarch); ok {
		res.AssetName = asset.Name
		res.AssetURL = asset.DownloadURL
		res.AssetSize = asset.Size
	}
	if cs, ok := FindChecksumAsset(rel.Assets); ok {
		res.ChecksumURL = cs.DownloadURL
	}
	return res, nil
}

// MatchAsset 根据操作系统与架构挑选最合适的 Release 资产。
func MatchAsset(assets []ReleaseAsset, goos, goarch string) (ReleaseAsset, bool) {
	osTokens := osMatchTokens(goos)
	archTokens := archMatchTokens(goarch)
	if len(osTokens) == 0 || len(archTokens) == 0 {
		return ReleaseAsset{}, false
	}

	var (
		best      ReleaseAsset
		bestScore int
		found     bool
	)
	for _, asset := range assets {
		lower := strings.ToLower(asset.Name)
		if strings.HasSuffix(lower, ".txt") || strings.HasSuffix(lower, ".sha256") || strings.HasSuffix(lower, ".sig") {
			continue
		}
		if !containsAnyToken(lower, osTokens) || !containsAnyToken(lower, archTokens) {
			continue
		}
		score := 1
		switch goos {
		case "darwin":
			if strings.HasSuffix(lower, ".zip") {
				score = 10
			} else if strings.HasSuffix(lower, ".dmg") {
				score = 5
			}
		case "windows":
			if strings.HasSuffix(lower, ".zip") {
				score = 10
			} else if strings.HasSuffix(lower, ".exe") {
				score = 8
			}
		}
		if !found || score > bestScore {
			best = asset
			bestScore = score
			found = true
		}
	}
	return best, found
}

// FindChecksumAsset 在资产列表中寻找 SHA256SUMS.txt 校验文件。
func FindChecksumAsset(assets []ReleaseAsset) (ReleaseAsset, bool) {
	for _, a := range assets {
		lower := strings.ToLower(a.Name)
		if lower == "sha256sums.txt" || lower == "checksums.txt" {
			return a, true
		}
	}
	return ReleaseAsset{}, false
}

// ParseSHA256Sums 从标准 sha256sum 文本中提取指定文件名的十六进制摘要。
func ParseSHA256Sums(content, filename string) string {
	target := strings.TrimSpace(filename)
	for _, line := range strings.Split(content, "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) < 2 {
			continue
		}
		name := strings.TrimPrefix(fields[1], "*")
		name = strings.TrimPrefix(name, "./")
		if name == target && len(fields[0]) == 64 {
			return strings.ToLower(fields[0])
		}
	}
	return ""
}

// AllowedDownloadURL 验证更新下载链接是否来自受信任的 GitHub 域名。
func (c *Client) AllowedDownloadURL(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if c.AllowInsecureDownload && (u.Scheme == "http" || u.Scheme == "https") &&
		(host == "127.0.0.1" || host == "localhost" || host == "::1") {
		return true
	}
	if u.Scheme != "https" {
		return false
	}
	if host == "github.com" || host == "api.github.com" ||
		host == "objects.githubusercontent.com" ||
		host == "release-assets.githubusercontent.com" ||
		strings.HasSuffix(host, ".githubusercontent.com") {
		return true
	}
	return false
}

func osMatchTokens(goos string) []string {
	switch goos {
	case "darwin":
		return []string{"darwin", "macos", "osx"}
	case "windows":
		return []string{"windows", "win"}
	case "linux":
		return []string{"linux"}
	default:
		return nil
	}
}

func archMatchTokens(goarch string) []string {
	switch goarch {
	case "amd64":
		return []string{"amd64", "x86_64", "x64"}
	case "arm64":
		return []string{"arm64", "aarch64"}
	default:
		return nil
	}
}

func containsAnyToken(s string, tokens []string) bool {
	for _, tok := range tokens {
		if strings.Contains(s, tok) {
			return true
		}
	}
	return false
}
