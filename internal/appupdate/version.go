package appupdate

import (
	"strconv"
	"strings"
)

const (
	AppName     = "番茄阅读器"
	RepoOwner   = "trah01"
	RepoName    = "tomato-web"
	RepoURL     = "https://github.com/" + RepoOwner + "/" + RepoName
	ReleasesURL = RepoURL + "/releases"
)

// Version 为当前构建版本，发布构建时通过 -ldflags 注入（例如 v1.0.0）。
var Version = "dev"

type semver struct {
	major int
	minor int
	patch int
	pre   string
	valid bool
}

// ParseSemver 解析类似 v1.2.3 或 1.2.3-beta.1 的版本号。
func ParseSemver(raw string) (semver, bool) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "v")
	s = strings.TrimPrefix(s, "V")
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
	if len(parts) < 2 || len(parts) > 3 {
		return semver{}, false
	}
	major, err := strconv.Atoi(parts[0])
	if err != nil || major < 0 {
		return semver{}, false
	}
	minor, err := strconv.Atoi(parts[1])
	if err != nil || minor < 0 {
		return semver{}, false
	}
	patch := 0
	if len(parts) == 3 {
		patch, err = strconv.Atoi(parts[2])
		if err != nil || patch < 0 {
			return semver{}, false
		}
	}
	return semver{major: major, minor: minor, patch: patch, pre: pre, valid: true}, true
}

// CompareVersions 比较两个语义化版本号：a > b 返回 1，a < b 返回 -1，相等返回 0。
func CompareVersions(a, b string) int {
	va, okA := ParseSemver(a)
	vb, okB := ParseSemver(b)
	if !okA || !okB {
		na := strings.TrimPrefix(strings.TrimSpace(a), "v")
		nb := strings.TrimPrefix(strings.TrimSpace(b), "v")
		return strings.Compare(na, nb)
	}
	if va.major != vb.major {
		return cmpInt(va.major, vb.major)
	}
	if va.minor != vb.minor {
		return cmpInt(va.minor, vb.minor)
	}
	if va.patch != vb.patch {
		return cmpInt(va.patch, vb.patch)
	}
	// 正式版高于预发布版：1.0.0 > 1.0.0-beta.1
	switch {
	case va.pre == "" && vb.pre != "":
		return 1
	case va.pre != "" && vb.pre == "":
		return -1
	default:
		return strings.Compare(va.pre, vb.pre)
	}
}

// IsDevVersion 判断版本号是否为未打标签的开发版本。
func IsDevVersion(v string) bool {
	_, ok := ParseSemver(v)
	return !ok
}

// IsUpdateAvailable 判断 latest 是否比 current 更新。开发版默认不强制提示更新。
func IsUpdateAvailable(current, latest string) bool {
	if strings.TrimSpace(latest) == "" || IsDevVersion(current) {
		return false
	}
	return CompareVersions(latest, current) > 0
}

func cmpInt(a, b int) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}
