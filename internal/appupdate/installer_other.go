//go:build !darwin

package appupdate

import (
	"context"
	"errors"
)

func (m *Manager) canInAppUpdate() (bool, string) {
	return false, ""
}

func (m *Manager) applyPlatformUpdate(_ context.Context, _, _, _ string) error {
	return errors.New("当前平台暂不支持应用内自动替换，请通过浏览器下载最新安装包")
}
