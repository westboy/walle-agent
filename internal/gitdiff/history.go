package gitdiff

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/pmezard/go-difflib/difflib"
)

const maxSnapshotBytes = 512 << 10

// FilePatch 包含统一差异和原文引用，无法可靠比较时只返回原因。
type FilePatch struct {
	State, Content        string
	BeforeHash, AfterHash string
	Added, Removed        int
}

// WriteHistory 由单个 Run 独占。后续写入沿用首次基线并合并成净差异。
type WriteHistory struct {
	mu    sync.Mutex
	files map[string]*baseline
	bytes int
}

type baseline struct {
	text        string
	hash        string
	created     bool
	last        [sha256.Size]byte
	unavailable string
}

// WrittenHashes 返回本轮受管写入的最终回执，不从当前磁盘推断写入者。
func (h *WriteHistory) WrittenHashes() map[string]string {
	h.mu.Lock()
	defer h.mu.Unlock()
	hashes := make(map[string]string, len(h.files))
	for path, base := range h.files {
		if base.unavailable == "" {
			hashes[filepath.ToSlash(path)] = hex.EncodeToString(base.last[:])
		}
	}
	return hashes
}

// FileVersion 让局部替换和快照使用同一次受限读取的原文。
type FileVersion struct {
	Text        string
	Missing     bool
	Unavailable string
}

// ReadVersion 仅读取工作区内适合文本审阅的文件。
func ReadVersion(root *os.Root, path string) FileVersion {
	text, missing, reason := readBefore(root, path)
	return FileVersion{Text: text, Missing: missing, Unavailable: reason}
}

var ErrWriteConflict = errors.New("文件在上次写入后已变化，已停止写入，请先核对当前内容")

// CaptureWrite 在截断前备份首次写入的原文。仅写入成功后才提交本轮新基线和哈希。
func (h *WriteHistory) CaptureWrite(path string, version FileVersion, content string, appendMode bool, save func(string) (string, error)) (func() FilePatch, error) {
	before, created, reason := version.Text, version.Missing, version.Unavailable
	h.mu.Lock()
	previous := h.files[path]
	if previous != nil && previous.unavailable == "" && (created || reason != "" || sha256.Sum256([]byte(before)) != previous.last) {
		h.mu.Unlock()
		return nil, ErrWriteConflict
	}
	first := previous == nil
	if first && h.bytes+len(before) > 4<<20 {
		before, reason = "", "too_large"
	}
	h.mu.Unlock()
	if appendMode && len(content) <= maxSnapshotBytes {
		content = before + content
	}
	if len(content) > maxSnapshotBytes || strings.Count(content, "\n") > 10000 {
		reason = "too_large"
	} else if strings.IndexByte(content, 0) >= 0 || !utf8.ValidString(content) {
		reason = "binary"
	}
	var hash string
	if first && !created && reason == "" && save != nil {
		var err error
		hash, err = save(before)
		if err != nil {
			return nil, err
		}
	}
	return func() FilePatch {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.files == nil {
			h.files = make(map[string]*baseline)
		}
		base := h.files[path]
		if base == nil {
			base = &baseline{text: before, hash: hash, created: created}
			h.files[path] = base
			h.bytes += len(before)
		} else if created || sha256.Sum256([]byte(before)) != base.last {
			// 两次写入之间存在其他修改，不能把它们算到本轮名下。
			base.unavailable = "diverged"
		}
		if reason != "" {
			base.unavailable = reason
		}
		if base.unavailable != "" {
			return FilePatch{State: base.unavailable}
		}
		base.last = sha256.Sum256([]byte(content))
		state := "modified"
		if base.created {
			state = "added"
		} else if base.text == content {
			return FilePatch{State: "unchanged"}
		}
		diff, err := difflib.GetUnifiedDiffString(difflib.UnifiedDiff{A: patchLines(base.text), B: patchLines(content), Context: 3})
		if err != nil || len(diff) > maxDiffBytes {
			return FilePatch{State: "unavailable"}
		}
		return FilePatch{State: state, Content: diff, Added: strings.Count(diff, "\n+"), Removed: strings.Count(diff, "\n-"),
			BeforeHash: base.hash, AfterHash: hex.EncodeToString(base.last[:])}
	}, nil
}

func readBefore(root *os.Root, path string) (string, bool, string) {
	name := strings.ToLower(filepath.Base(path))
	if name == ".env" || strings.HasPrefix(name, ".env.") || strings.HasSuffix(name, ".pem") || strings.HasSuffix(name, ".key") {
		return "", false, "excluded"
	}
	info, err := root.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", true, ""
	}
	if err != nil || !info.Mode().IsRegular() {
		return "", false, "unavailable"
	}
	if info.Size() > maxSnapshotBytes {
		return "", false, "too_large"
	}
	f, err := root.Open(path)
	if err != nil {
		return "", false, "unavailable"
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxSnapshotBytes+1))
	if err != nil {
		return "", false, "unavailable"
	}
	if len(b) > maxSnapshotBytes || bytes.Count(b, []byte("\n")) > 10000 {
		return "", false, "too_large"
	}
	if bytes.IndexByte(b, 0) >= 0 || !utf8.Valid(b) {
		return "", false, "binary"
	}
	return string(b), false, ""
}

func patchLines(text string) []string {
	if text == "" {
		return nil
	}
	lines := strings.SplitAfter(text, "\n")
	last := len(lines) - 1
	if lines[last] == "" {
		return lines[:last]
	}
	lines[last] += "\n\\ No newline at end of file\n"
	return lines
}
