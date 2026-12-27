package observability

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const logHourLayout = "2006-01-02-15"

// FileOptions 是调用方已校验的本机日志配置。
type FileOptions struct {
	// Root 是各服务共用的绝对路径，后端只管理其下的 blog-backend。
	Root string
	// MaxBytes 是单卷达到后触发下次换卷的字节数。
	MaxBytes int64
	// MaxTotalBytes 是包含当前卷在内的服务日志总容量上限。
	MaxTotalBytes int64
	// MaxAge 是从历史卷最后一次修改起算的保留期限。
	MaxAge time.Duration
	// AutoClean 控制是否按期限和总容量清理历史卷。
	AutoClean bool
}

// RollingFile 串行接收 JSON 处理器输出的完整记录，按本地小时和大小换卷。
type RollingFile struct {
	mu       sync.Mutex
	options  FileOptions
	console  *slog.Logger
	lastWarn time.Time
	closed   bool

	dir     *os.Root
	file    *os.File
	hour    string
	size    int64
	total   int64
	history []os.FileInfo
}

// NewRollingFile 延迟到首次写入才访问磁盘。console 必须独立于文件输出。
func NewRollingFile(options FileOptions, console *slog.Logger) *RollingFile {
	return &RollingFile{options: options, console: console}
}

// Write 不拆分跨越大小上限的记录。文件故障只丢弃本次文件输出，下次写入重试。
func (w *RollingFile) Write(record []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed || len(record) == 0 {
		return len(record), nil
	}

	now := time.Now()
	hour := now.Format(logHourLayout)
	if w.file == nil || hour != w.hour || w.size >= w.options.MaxBytes {
		w.release()
		if err := w.open(hour); err != nil {
			w.warn()
			w.release()
			return len(record), nil
		}
	}
	n, err := w.file.Write(record)
	if err != nil {
		w.warn()
		w.release()
		return len(record), nil
	}
	w.size += int64(n)
	w.total += int64(n)
	if w.options.AutoClean {
		w.clean(now)
	}
	return n, nil
}

// Close 释放文件和目录句柄，重复关闭或后续写入均不会重新打开文件。
func (w *RollingFile) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.closed = true
	w.release()
	return nil
}

func (w *RollingFile) release() {
	if w.file != nil && w.file.Close() != nil {
		w.warn()
	}
	if w.dir != nil && w.dir.Close() != nil {
		w.warn()
	}
	w.file, w.dir, w.history = nil, nil, nil
}

func (w *RollingFile) warn() {
	if w.console != nil && time.Since(w.lastWarn) >= time.Minute {
		w.lastWarn = time.Now()
		w.console.Warn("本机日志文件操作失败，控制台输出不受影响")
	}
}

// 配置的根目录可信，只在其下创建并打开后端自己的日志目录。
func openLogDir(root string) (*os.Root, error) {
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, err
	}
	parent, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer func() { _ = parent.Close() }()

	const name = "blog-backend"
	if err := parent.Mkdir(name, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	info, err := parent.Lstat(name)
	if err != nil {
		return nil, err
	}
	if info.Mode().Type() != os.ModeDir {
		return nil, fs.ErrInvalid
	}
	child, err := parent.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	if actual, err := child.Stat("."); err != nil || !os.SameFile(info, actual) {
		_ = child.Close()
		return nil, fs.ErrInvalid
	}
	return child, nil
}

// 只在打开卷时扫描。重启按数字序号续写最后一卷，历史卷按最后写入时间排序。
func (w *RollingFile) open(hour string) error {
	dir, err := openLogDir(w.options.Root)
	if err != nil {
		return err
	}
	w.dir = dir
	entries, err := fs.ReadDir(dir.FS(), ".")
	if err != nil {
		return err
	}
	w.hour, w.size, w.total = hour, 0, 0
	latest, part := -1, -1
	for _, entry := range entries {
		stamp, number, ok := parseLogName(entry.Name())
		if !ok {
			continue
		}
		info, err := dir.Lstat(entry.Name())
		if err != nil {
			// 无法判断本小时最后一卷时，不回退到较早的卷。
			if stamp == hour {
				return err
			}
			w.warn()
			continue
		}
		if !info.Mode().IsRegular() {
			continue
		}
		if stamp == hour && number > part {
			latest, part = len(w.history), number
		}
		w.total += info.Size()
		w.history = append(w.history, info)
	}

	var current os.FileInfo
	name := hour + ".log"
	flags := os.O_WRONLY | os.O_APPEND
	if latest >= 0 && w.history[latest].Size() < w.options.MaxBytes {
		current = w.history[latest]
		name, w.size = current.Name(), current.Size()
		w.history = slices.Delete(w.history, latest, latest+1)
	} else {
		flags |= os.O_CREATE | os.O_EXCL
		if part == math.MaxInt {
			return fs.ErrInvalid
		}
		if latest >= 0 {
			name = fmt.Sprintf("%s.%03d.log", hour, part+1)
		}
	}
	w.file, err = dir.OpenFile(name, flags, 0o600)
	if err != nil {
		return err
	}
	// 已有卷在检查与打开之间可能被替换，确认句柄仍指向原文件后才能追加。
	if current != nil {
		actual, err := w.file.Stat()
		if err != nil || !os.SameFile(current, actual) {
			return fs.ErrInvalid
		}
	}
	slices.SortFunc(w.history, func(a, b os.FileInfo) int {
		if order := a.ModTime().Compare(b.ModTime()); order != 0 {
			return order
		}
		// 时间精度不足时，首卷排在 .001.log 之前，而不是按文件名字典序排序。
		ah, an, _ := parseLogName(a.Name())
		bh, bn, _ := parseLogName(b.Name())
		return cmp.Or(cmp.Compare(ah, bh), cmp.Compare(an, bn))
	})
	return nil
}

// 只认本服务可生成的文件名，排除无效日期、零序号及非标准补零。
func parseLogName(name string) (string, int, bool) {
	base, ok := strings.CutSuffix(name, ".log")
	if !ok {
		return "", 0, false
	}
	hour, suffix, numbered := strings.Cut(base, ".")
	if _, err := time.Parse(logHourLayout, hour); err != nil || len(hour) != len(logHourLayout) {
		return "", 0, false
	}
	if !numbered {
		return hour, 0, true
	}
	n, err := strconv.Atoi(suffix)
	return hour, n, err == nil && n > 0 && fmt.Sprintf("%03d", n) == suffix
}

// 当前卷只计入总量，不在历史队列中。未到期且未触及容量时无需访问目录。
func (w *RollingFile) clean(now time.Time) {
	for len(w.history) > 0 {
		old := w.history[0]
		if now.Sub(old.ModTime()) < w.options.MaxAge && w.total < w.options.MaxTotalBytes {
			return
		}
		info, err := w.dir.Lstat(old.Name())
		if err == nil && info.Mode().IsRegular() && os.SameFile(old, info) {
			err = w.dir.Remove(old.Name())
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			w.warn()
			return
		}
		w.total -= old.Size()
		w.history = w.history[1:]
	}
}
