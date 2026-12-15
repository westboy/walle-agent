package app

import (
	"compress/gzip"
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	logDirectory = "logs"
	activeLog    = "walle.log"
	logLimit     = 20 << 20
	logBackups   = 5
	logMaxAge    = 7 * 24 * time.Hour
	archiveTime  = "20060102T150405.000000000Z"
)

// logFile 的写入、归档与关闭串行完成。解锁数据目录前不能留下后台压缩任务。
// 所有错误只返回给应用，避免第三方轮转器将绝对路径直接输出到 stderr。
type logFile struct {
	mu          sync.Mutex
	dir         *os.Root
	file        *os.File
	size, limit int64
}

func openLogFile(dataDir string, limit int64, jsonLines bool) (*logFile, error) {
	data, err := os.OpenRoot(dataDir)
	if err != nil {
		return nil, err
	}
	defer data.Close()
	if err := data.Mkdir(logDirectory, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	info, err := data.Lstat(logDirectory)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fs.ErrInvalid
	}
	dir, err := data.OpenRoot(logDirectory)
	if err != nil {
		return nil, err
	}
	l := &logFile{dir: dir, limit: limit}
	if err := l.open(jsonLines); err != nil {
		return nil, errors.Join(err, l.Close())
	}
	return l, nil
}

func (l *logFile) open(jsonLines bool) error {
	info, err := l.dir.Lstat(activeLog)
	if err == nil && !info.Mode().IsRegular() {
		return fs.ErrInvalid
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	l.file, err = l.dir.OpenFile(activeLog, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	info, err = l.file.Stat()
	if err != nil {
		return err
	}
	l.size = info.Size()
	// 两种格式共用 walle.log，切换时先归档，避免旧文本破坏逐行 JSON 解析。
	if l.size > 0 {
		var first [1]byte
		if _, err := l.file.ReadAt(first[:], 0); err != nil {
			return err
		}
		if (first[0] == '{') != jsonLines {
			return l.rotate()
		}
	}
	return l.prune()
}

func (l *logFile) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return 0, os.ErrClosed
	}
	if int64(len(p)) > l.limit {
		return 0, io.ErrShortWrite
	}
	if l.size+int64(len(p)) > l.limit {
		if err := l.rotate(); err != nil {
			return 0, err
		}
	}
	n, err := l.file.WriteAt(p, l.size)
	l.size += int64(n)
	return n, err
}

// 先发布完整压缩包，再截断原文件。中途发生磁盘错误时仍有原记录可查。
func (l *logFile) rotate() error {
	name := activeLog + "." + time.Now().UTC().Format(archiveTime) + ".gz"
	temp := name + ".tmp"
	out, err := l.dir.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	gz := gzip.NewWriter(out)
	_, copyErr := io.Copy(gz, io.NewSectionReader(l.file, 0, l.size))
	err = errors.Join(copyErr, gz.Close(), out.Sync(), out.Close())
	if err == nil {
		err = l.dir.Rename(temp, name)
	}
	if err != nil {
		return errors.Join(err, l.dir.Remove(temp))
	}
	if err := l.file.Truncate(0); err != nil {
		return err
	}
	l.size = 0
	return l.prune()
}

func isLogArchive(name string) bool {
	if !strings.HasPrefix(name, activeLog+".") || !strings.HasSuffix(name, ".gz") {
		return false
	}
	stamp := strings.TrimSuffix(strings.TrimPrefix(name, activeLog+"."), ".gz")
	_, err := time.Parse(archiveTime, stamp)
	return err == nil
}

// 只清理本应用命名的归档以及上次异常退出留下的未完成压缩包。
func (l *logFile) prune() error {
	entries, err := fs.ReadDir(l.dir.FS(), ".")
	if err != nil {
		return err
	}
	var names []string
	for _, entry := range entries {
		name := entry.Name()
		final := strings.TrimSuffix(name, ".tmp")
		if !entry.Type().IsRegular() || !isLogArchive(final) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if name != final || time.Since(info.ModTime()) > logMaxAge {
			if err := l.dir.Remove(name); err != nil {
				return err
			}
			continue
		}
		names = append(names, name)
	}
	// fs.ReadDir 已按文件名排序，归档名使用固定宽度 UTC 时间。
	for len(names) > logBackups {
		if err := l.dir.Remove(names[0]); err != nil {
			return err
		}
		names = names[1:]
	}
	return nil
}

func (l *logFile) Sync() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return os.ErrClosed
	}
	return l.file.Sync()
}

func (l *logFile) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	var err error
	if l.file != nil {
		err = errors.Join(l.file.Sync(), l.file.Close())
		l.file = nil
	}
	if l.dir != nil {
		err = errors.Join(err, l.dir.Close())
		l.dir = nil
	}
	return err
}
