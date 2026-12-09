package inbound

import (
	"bytes"
	_ "embed"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// defaultContent 与安装包内的 config/inbound/inbound.json 保持逐字节一致；
// 安装包被热更新替换后，运行时仍有一份可重放的出厂配置。
//
//go:embed default.json
var defaultContent []byte

// DefaultContent 返回内置出厂入站配置。
func DefaultContent() []byte { return append([]byte(nil), defaultContent...) }

// EnsureInitialized 在被清空或删除的配置位置写回出厂配置。
// 只有完全没有内容的文件才重建：非空但无效的 JSON 保留原文，
// 交给校验报错，避免覆盖用户仍想手工修复的数据。
func EnsureInitialized(path string) error {
	content, err := os.ReadFile(path)
	switch {
	case err == nil && !uninitialized(content):
		return nil
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	// 先写同目录临时文件再改名，避免并发读取到半份配置。
	temporary := path + ".init"
	if err := os.WriteFile(temporary, defaultContent, 0o600); err != nil {
		return err
	}
	if err := os.Rename(temporary, path); err != nil {
		_ = os.Remove(temporary)
		return err
	}
	return nil
}

// 空白与 JSON null 都不携带任何配置，按未初始化处理。
func uninitialized(content []byte) bool {
	trimmed := bytes.TrimSpace(content)
	return len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null"))
}
