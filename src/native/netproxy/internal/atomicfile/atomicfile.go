// Package atomicfile 提供跨平台一致的临时文件落盘与原子替换工具。
package atomicfile

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
)

// WriteTemp 将数据写入目标目录的临时文件、设置权限并同步落盘，返回临时文件路径。
// 调用方负责后续重命名或清理该临时文件。
func WriteTemp(dir, pattern string, data []byte, mode fs.FileMode) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	file, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return "", err
	}
	tempPath := file.Name()
	success := false
	defer func() {
		if !success {
			_ = file.Close()
			_ = os.Remove(tempPath)
		}
	}()
	if err := file.Chmod(mode); err != nil {
		return "", err
	}
	if _, err := file.Write(data); err != nil {
		return "", err
	}
	if err := file.Sync(); err != nil {
		return "", err
	}
	if err := file.Close(); err != nil {
		return "", err
	}
	success = true
	return tempPath, nil
}

// Write 将数据原子写入 path，并在 Windows 上处理目标已存在时的重命名冲突。
func Write(path string, data []byte, pattern string, mode fs.FileMode) error {
	tempPath, err := WriteTemp(filepath.Dir(path), pattern, data, mode)
	if err != nil {
		return err
	}
	if err := Rename(tempPath, path); err != nil {
		_ = os.Remove(tempPath)
		return err
	}
	return nil
}

// Rename 将临时文件原子替换到目标路径，兼容 Windows 覆盖已有文件的语义差异。
func Rename(tempPath, targetPath string) error {
	if err := os.Rename(tempPath, targetPath); err != nil {
		if runtime.GOOS != "windows" || !errors.Is(err, os.ErrExist) {
			return err
		}
		if removeErr := os.Remove(targetPath); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			return removeErr
		}
		return os.Rename(tempPath, targetPath)
	}
	if runtime.GOOS != "windows" {
		if dir, err := os.Open(filepath.Dir(targetPath)); err == nil {
			_ = dir.Sync()
			_ = dir.Close()
		}
	}
	return nil
}
