package observability

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// 使用启动时可执行文件的摘要，覆盖 IDE 临时构建、未提交源码及没有 .git 的容器构建。
func executableVersion() (string, error) {
	path, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("定位 API 程序: %w", err)
	}
	file, err := os.OpenInRoot(filepath.Dir(path), filepath.Base(path))
	if err != nil {
		return "", fmt.Errorf("读取 API 程序: %w", err)
	}
	digest := sha256.New()
	_, copyErr := io.Copy(digest, file)
	if err := errors.Join(copyErr, file.Close()); err != nil {
		return "", fmt.Errorf("计算 API 程序摘要: %w", err)
	}
	return fmt.Sprintf("sha256:%x", digest.Sum(nil)), nil
}
