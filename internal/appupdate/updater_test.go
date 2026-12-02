package appupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestVersionComparison(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"v1.0.0", "v1.0.0", 0},
		{"v1.0.1", "v1.0.0", 1},
		{"v1.0.0", "v1.0.1", -1},
		{"v1.2.0", "v1.10.0", -1},
		{"v2.0.0", "v1.9.9", 1},
		{"v1.0.0", "v1.0.0-beta.1", 1},
		{"v1.0.0-alpha.1", "v1.0.0-beta.1", -1},
		{"1.2", "v1.2.0", 0},
	}
	for _, tc := range cases {
		if got := CompareVersions(tc.a, tc.b); got != tc.want {
			t.Errorf("CompareVersions(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}

	if IsUpdateAvailable("dev", "v1.0.0") {
		t.Fatal("dev build should not report mandatory update")
	}
	if !IsUpdateAvailable("v0.1.0", "v0.2.0") {
		t.Fatal("v0.1.0 -> v0.2.0 should report update available")
	}
	if IsUpdateAvailable("v1.0.0", "v1.0.0") {
		t.Fatal("same version should not report update")
	}
}

func TestMatchAssetAllTargets(t *testing.T) {
	assets := []ReleaseAsset{
		{Name: "tomato-reader-v1.0.0-windows-amd64.zip", DownloadURL: "https://github.com/trah01/tomato-web/releases/download/v1.0.0/tomato-reader-v1.0.0-windows-amd64.zip"},
		{Name: "tomato-reader-v1.0.0-windows-arm64.zip", DownloadURL: "https://github.com/trah01/tomato-web/releases/download/v1.0.0/tomato-reader-v1.0.0-windows-arm64.zip"},
		{Name: "tomato-reader-v1.0.0-darwin-amd64.zip", DownloadURL: "https://github.com/trah01/tomato-web/releases/download/v1.0.0/tomato-reader-v1.0.0-darwin-amd64.zip"},
		{Name: "tomato-reader-v1.0.0-darwin-arm64.zip", DownloadURL: "https://github.com/trah01/tomato-web/releases/download/v1.0.0/tomato-reader-v1.0.0-darwin-arm64.zip"},
		{Name: "SHA256SUMS.txt", DownloadURL: "https://github.com/trah01/tomato-web/releases/download/v1.0.0/SHA256SUMS.txt"},
	}

	targets := []struct {
		goos, goarch, want string
	}{
		{"windows", "amd64", "tomato-reader-v1.0.0-windows-amd64.zip"},
		{"windows", "arm64", "tomato-reader-v1.0.0-windows-arm64.zip"},
		{"darwin", "amd64", "tomato-reader-v1.0.0-darwin-amd64.zip"},
		{"darwin", "arm64", "tomato-reader-v1.0.0-darwin-arm64.zip"},
	}
	for _, tc := range targets {
		got, ok := MatchAsset(assets, tc.goos, tc.goarch)
		if !ok || got.Name != tc.want {
			t.Errorf("MatchAsset(%s/%s) = (%q, %v), want %q", tc.goos, tc.goarch, got.Name, ok, tc.want)
		}
	}

	cs, ok := FindChecksumAsset(assets)
	if !ok || cs.Name != "SHA256SUMS.txt" {
		t.Fatalf("FindChecksumAsset = (%+v, %v), want SHA256SUMS.txt", cs, ok)
	}
}

func TestParseSHA256SumsAndAllowedURL(t *testing.T) {
	sum := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	body := sum + "  tomato-reader-v1.0.0-darwin-arm64.zip\n"
	if got := ParseSHA256Sums(body, "tomato-reader-v1.0.0-darwin-arm64.zip"); got != sum {
		t.Fatalf("ParseSHA256Sums = %q, want %q", got, sum)
	}

	c := NewClient("v1.0.0")
	if !c.AllowedDownloadURL("https://github.com/trah01/tomato-web/releases/download/v1.0.0/a.zip") {
		t.Fatal("github.com release URL should be allowed")
	}
	if !c.AllowedDownloadURL("https://objects.githubusercontent.com/github-production-release-asset/123") {
		t.Fatal("objects.githubusercontent.com should be allowed")
	}
	if c.AllowedDownloadURL("https://evil.example.com/a.zip") {
		t.Fatal("untrusted domain must be rejected")
	}
	if c.AllowedDownloadURL("http://github.com/trah01/tomato-web/releases/download/v1.0.0/a.zip") {
		t.Fatal("plain HTTP github URL must be rejected")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func testHandlerClient(h http.Handler) *http.Client {
	return &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			return rec.Result(), nil
		}),
	}
}

func TestClientCheckAndDownloadVerify(t *testing.T) {
	payload := []byte("fake-release-zip-bytes-for-checksum-verification")
	digestArr := sha256.Sum256(payload)
	digestHex := hex.EncodeToString(digestArr[:])

	const baseURL = "https://api.github.com"
	const dlBase = "https://github.com/trah01/tomato-web/releases/download/v1.2.0"

	hc := testHandlerClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/trah01/tomato-web/releases/latest":
			_ = json.NewEncoder(w).Encode(ReleaseInfo{
				TagName: "v1.2.0",
				Name:    "v1.2.0 桌面版",
				Body:    "新增桌面版支持",
				HTMLURL: "https://github.com/trah01/tomato-web/releases/tag/v1.2.0",
				Assets: []ReleaseAsset{
					{
						Name:        "tomato-reader-v1.2.0-darwin-arm64.zip",
						DownloadURL: dlBase + "/tomato-reader-v1.2.0-darwin-arm64.zip",
						Size:        int64(len(payload)),
					},
					{
						Name:        "SHA256SUMS.txt",
						DownloadURL: dlBase + "/SHA256SUMS.txt",
					},
				},
			})
		case "/trah01/tomato-web/releases/download/v1.2.0/tomato-reader-v1.2.0-darwin-arm64.zip":
			_, _ = w.Write(payload)
		case "/trah01/tomato-web/releases/download/v1.2.0/SHA256SUMS.txt":
			_, _ = w.Write([]byte(digestHex + "  tomato-reader-v1.2.0-darwin-arm64.zip\n"))
		default:
			http.NotFound(w, r)
		}
	}))

	c := &Client{
		APIBase:        baseURL,
		Owner:          "trah01",
		Repo:           "tomato-web",
		CurrentVersion: "v1.0.0",
		OS:             "darwin",
		Arch:           "arm64",
		HTTPClient:     hc,
	}

	res, err := c.Check(context.Background())
	if err != nil {
		t.Fatalf("Check failed: %v", err)
	}
	if !res.HasUpdate || res.LatestVersion != "v1.2.0" || res.AssetName != "tomato-reader-v1.2.0-darwin-arm64.zip" {
		t.Fatalf("unexpected CheckResult: %+v", res)
	}

	mgr := NewManager(ManagerOptions{Client: c, Desktop: true})
	mgr.downloadHTTP = hc

	dst := filepath.Join(t.TempDir(), "update.zip")
	gotDigest, err := mgr.downloadFile(context.Background(), res.AssetURL, dst, res.LatestVersion, res.AssetSize)
	if err != nil {
		t.Fatalf("downloadFile failed: %v", err)
	}
	if gotDigest != digestHex {
		t.Fatalf("digest=%s, want %s", gotDigest, digestHex)
	}
	if err := mgr.verifyChecksum(context.Background(), res.ChecksumURL, res.AssetName, gotDigest); err != nil {
		t.Fatalf("verifyChecksum failed: %v", err)
	}
	if err := mgr.verifyChecksum(context.Background(), res.ChecksumURL, res.AssetName, "ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff"); err == nil {
		t.Fatal("mismatched checksum should fail")
	}
}

func TestClientCheckNoRelease(t *testing.T) {
	c := &Client{
		APIBase:        "https://api.github.com",
		Owner:          "trah01",
		Repo:           "tomato-web",
		CurrentVersion: "v1.0.0",
		HTTPClient:     testHandlerClient(http.NotFoundHandler()),
	}
	_, err := c.Check(context.Background())
	if !errors.Is(err, ErrNoRelease) {
		t.Fatalf("err=%v, want ErrNoRelease", err)
	}
}

func TestDarwinBundleResolution(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("darwin-only bundle helper test")
	}
	got, err := ResolveAppBundlePath("/Applications/TomatoReader.app/Contents/MacOS/tomato-reader")
	if err != nil || got != "/Applications/TomatoReader.app" {
		t.Fatalf("ResolveAppBundlePath = (%q, %v)", got, err)
	}
	if _, err := ResolveAppBundlePath("/usr/local/bin/tomato-reader"); err == nil {
		t.Fatal("non-bundle binary path should return error")
	}

	// 验证解压目录扫描逻辑
	dir := t.TempDir()
	fakeApp := filepath.Join(dir, "TomatoReader.app")
	if err := os.MkdirAll(filepath.Join(fakeApp, "Contents", "MacOS"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fakeApp, "Contents", "Info.plist"), []byte("<plist/>"), 0o644); err != nil {
		t.Fatal(err)
	}
	found, err := findExtractedAppBundle(dir)
	if err != nil || found != fakeApp {
		t.Fatalf("findExtractedAppBundle = (%q, %v), want %q", found, err, fakeApp)
	}
}
