//go:build darwin

package appupdate

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDarwinBundleResolution(t *testing.T) {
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
