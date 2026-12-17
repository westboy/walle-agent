package rag

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"walle-agent/internal/storage"
)

// ImportStage 表示一次导入或重嵌入的可见阶段。
type ImportStage string

const (
	ImportStageParsing   ImportStage = "parsing"
	ImportStageChunking  ImportStage = "chunking"
	ImportStageEmbedding ImportStage = "embedding"
	ImportStageStoring   ImportStage = "storing"
	ImportStageComplete  ImportStage = "complete"
)

// ImportProgress 是发送给界面的轻量进度快照，不包含文档正文或宿主路径。
type ImportProgress struct {
	Stage     ImportStage `json:"stage"`
	Completed int         `json:"completed"`
	Total     int         `json:"total"`
	Message   string      `json:"message"`
}

// ImportOptions 控制重复内容处理与进度回报。
type ImportOptions struct {
	ReplaceDuplicate  bool
	ReplaceDocumentID string
	Progress          func(ImportProgress)
}

type sourceMetadata struct {
	hash       string
	size       int64
	modifiedAt time.Time
}

func inspectSource(path string) (sourceMetadata, error) {
	file, err := os.Open(path)
	if err != nil {
		return sourceMetadata{}, err
	}
	defer file.Close()
	stat, err := file.Stat()
	if err != nil {
		return sourceMetadata{}, err
	}
	if !stat.Mode().IsRegular() {
		return sourceMetadata{}, errors.New("源路径不是普通文件")
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return sourceMetadata{}, err
	}
	return sourceMetadata{hash: hex.EncodeToString(hash.Sum(nil)), size: stat.Size(), modifiedAt: stat.ModTime().UTC()}, nil
}

func ensureSourceUnchanged(path string, before sourceMetadata) error {
	after, err := inspectSource(path)
	if err != nil {
		return err
	}
	if after.hash != before.hash || after.size != before.size || !after.modifiedAt.Equal(before.modifiedAt) {
		return &OperationError{Code: ErrorCodeSourceModified, Message: "文件在导入期间发生变化，请重新导入", Action: ErrorActionReplaceSource, Err: errors.New("source changed during import")}
	}
	return nil
}

func reportProgress(options ImportOptions, stage ImportStage, completed, total int, message string) {
	if options.Progress == nil {
		return
	}
	options.Progress(ImportProgress{Stage: stage, Completed: completed, Total: total, Message: message})
}

// RecoverInterruptedImports 在持锁进程启动时收敛遗留 pending 文档，使其具备明确重试入口。
func (s *Store) RecoverInterruptedImports(ctx context.Context) (int64, error) {
	count, err := s.docRepo.MarkPendingInterrupted(ctx)
	if err != nil {
		return 0, err
	}
	if count > 0 {
		s.invalidateIndex()
	}
	return count, nil
}

// CountDocumentsForModelSwitch 返回切换模型后将退出检索的文档数量。
func (s *Store) CountDocumentsForModelSwitch(ctx context.Context, modelRef string) (int, error) {
	return s.docRepo.CountForModelSwitch(ctx, modelRef)
}

// annotateSourceState 仅补充展示元信息，不读取或返回文件正文。
func annotateSourceState(documents []storage.Document) {
	for i := range documents {
		if documents[i].Path == "" {
			documents[i].SourceState = "missing"
			continue
		}
		stat, err := os.Stat(documents[i].Path)
		if err != nil {
			documents[i].SourceState = "missing"
			continue
		}
		if !documents[i].SourceModifiedAt.IsZero() && (!stat.ModTime().UTC().Equal(documents[i].SourceModifiedAt) || stat.Size() != documents[i].SizeBytes) {
			documents[i].SourceState = "modified"
			continue
		}
		documents[i].SourceState = "available"
	}
}

func sourceDisplayName(path string) string {
	return filepath.Base(path)
}
