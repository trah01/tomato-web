//go:build darwin

package appupdate

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// ResolveAppBundlePath 从可执行文件路径解析所属的 macOS .app 包路径。
func ResolveAppBundlePath(exePath string) (string, error) {
	clean := filepath.Clean(exePath)
	macOSDir := filepath.Dir(clean)
	contentsDir := filepath.Dir(macOSDir)
	appDir := filepath.Dir(contentsDir)
	if filepath.Base(macOSDir) != "MacOS" || filepath.Base(contentsDir) != "Contents" || !strings.HasSuffix(appDir, ".app") {
		return "", errors.New("当前并非从 macOS .app 应用包启动")
	}
	return appDir, nil
}

func currentAppBundle() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return ResolveAppBundlePath(exe)
}

func (m *Manager) canInAppUpdate() (bool, string) {
	if !m.desktop {
		return false, ""
	}
	bundlePath, err := currentAppBundle()
	if err != nil {
		return false, err.Error()
	}
	if strings.Contains(bundlePath, "/AppTranslocation/") {
		return false, "当前运行在 macOS 安全隔离目录，请先将应用移入「应用程序」文件夹后再应用内更新"
	}
	if !isDirWritable(filepath.Dir(bundlePath)) {
		return false, "当前应用所在目录不可写，请将应用移至可写目录（如「应用程序」）或手动覆盖更新"
	}
	return true, ""
}

func isDirWritable(dir string) bool {
	f, err := os.CreateTemp(dir, ".tomato-write-check-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true
}

func (m *Manager) applyPlatformUpdate(ctx context.Context, version, zipPath, tmpDir string) error {
	targetApp, err := currentAppBundle()
	if err != nil {
		return err
	}

	m.setStatus(InstallStatus{
		State:   "extracting",
		Version: version,
		Message: "正在解压新版本应用包…",
		Percent: 100,
	})

	extractDir := filepath.Join(tmpDir, "extracted")
	if err := os.MkdirAll(extractDir, 0o700); err != nil {
		return fmt.Errorf("创建解压目录失败: %w", err)
	}
	cmd := exec.CommandContext(ctx, "/usr/bin/ditto", "-x", "-k", zipPath, extractDir)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("解压安装包失败: %v（%s）", err, strings.TrimSpace(string(out)))
	}

	newApp, err := findExtractedAppBundle(extractDir)
	if err != nil {
		return err
	}

	m.setStatus(InstallStatus{
		State:   "installing",
		Version: version,
		Message: "正在准备替换并重启应用…",
		Percent: 100,
	})

	scriptPath := filepath.Join(tmpDir, "apply-update.sh")
	if err := os.WriteFile(scriptPath, []byte(macOSUpdateScript), 0o700); err != nil {
		return fmt.Errorf("写入更新脚本失败: %w", err)
	}

	helper := exec.Command("/bin/sh", scriptPath, strconv.Itoa(os.Getpid()), targetApp, newApp, tmpDir)
	helper.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := helper.Start(); err != nil {
		return fmt.Errorf("启动更新进程失败: %w", err)
	}
	_ = helper.Process.Release()

	m.setStatus(InstallStatus{
		State:   "restarting",
		Version: version,
		Message: "更新已就绪，正在重启应用…",
		Percent: 100,
	})

	// 留出短暂窗口让前端状态轮询拿到 restarting 状态后再优雅退出。
	time.Sleep(450 * time.Millisecond)
	if m.quitFunc != nil {
		m.quitFunc()
	} else {
		os.Exit(0)
	}
	return nil
}

func findExtractedAppBundle(extractDir string) (string, error) {
	var found string
	err := filepath.WalkDir(extractDir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && strings.HasSuffix(d.Name(), ".app") {
			if _, statErr := os.Stat(filepath.Join(p, "Contents", "Info.plist")); statErr == nil {
				if _, macErr := os.Stat(filepath.Join(p, "Contents", "MacOS")); macErr == nil {
					found = p
					return filepath.SkipAll
				}
			}
		}
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("扫描解压目录失败: %w", err)
	}
	if found == "" {
		return "", errors.New("安装包中未找到有效的 macOS .app 应用包")
	}
	return found, nil
}

const macOSUpdateScript = `#!/bin/sh
set -e
OLD_PID="$1"
TARGET_APP="$2"
NEW_APP="$3"
TMP_DIR="$4"
BACKUP_APP="${TARGET_APP}.backup.$$"

i=0
while kill -0 "$OLD_PID" 2>/dev/null && [ "$i" -lt 75 ]; do
  sleep 0.2
  i=$((i + 1))
done

mv "$TARGET_APP" "$BACKUP_APP"
if mv "$NEW_APP" "$TARGET_APP" 2>/dev/null || /usr/bin/ditto "$NEW_APP" "$TARGET_APP"; then
  rm -rf "$BACKUP_APP"
else
  mv "$BACKUP_APP" "$TARGET_APP" 2>/dev/null || true
  exit 1
fi

xattr -dr com.apple.quarantine "$TARGET_APP" 2>/dev/null || true
/usr/bin/open -n "$TARGET_APP"
rm -rf "$TMP_DIR"
`
