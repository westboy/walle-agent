package builtin

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"walle-agent/internal/gitdiff"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	workspacepkg "walle-agent/internal/workspace"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
	"go.uber.org/zap"
)

type fileWriteInput struct {
	Path    string  `json:"path" jsonschema_description:"目标文件路径（相对主工作区或绝对路径；只读附加工作区不可写，其他项目外路径需要完全访问）"`
	Content string  `json:"content" jsonschema_description:"默认写入完整内容，追加时传新增内容，局部替换时传替换后的片段"`
	Append  bool    `json:"append" jsonschema_description:"是否追加而非覆盖（默认 false）"`
	OldText *string `json:"oldText,omitempty" jsonschema_description:"局部替换时填写非空原文；创建、覆盖或追加时省略或留空。非空原文按 CRLF/LF 等价匹配后必须恰好出现一次，不可与 append 同用"`
}

func (in *fileWriteInput) UnmarshalJSON(data []byte) error {
	type plain fileWriteInput
	var decoded plain
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	if raw, ok := fields["oldText"]; ok && bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return errors.New("oldText 不能为 null；局部替换请提供非空字符串")
	}
	// 部分模型侧 Schema 会把可选字段列入 required，从而用空字符串占位。
	// 空 oldText 不具备局部替换语义，统一按未提供处理，避免创建/覆盖/追加被误拒绝。
	if decoded.OldText != nil && *decoded.OldText == "" {
		decoded.OldText = nil
	}
	*in = fileWriteInput(decoded)
	return nil
}

func rejectFileWrite(ctx context.Context, reason, path string, err error) (string, error) {
	tools.ReportToolRejected(ctx, reason, path)
	return "", fmt.Errorf("%w: %w", tools.ErrToolRejected, err)
}

func fileWriteNotStarted(err error) error {
	return fmt.Errorf("%w: %w", tools.ErrToolNotStarted, err)
}

func fileWriteAfterUnknown(err error) error {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, tools.ErrOperationOutcome) || errors.Is(err, tools.ErrOperationEvidence) || errors.Is(err, tools.ErrWorkspaceIdentity) {
		return err
	}
	// 普通写后未确认只如实记入回执并交模型核对现场，不升级为停轮哨兵 ErrOperationOutcome。
	return fmt.Errorf("写入结果未完全确认: %w", err)
}

func fileWriteAfterEffectError(ctx context.Context, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if rc, ok := tools.RunContextFrom(ctx); ok && rc != nil && rc.FullAccess != nil && rc.ValidateFullAccessSession != nil {
		if scopeErr := rc.ValidateFullAccessSession(ctx); scopeErr != nil {
			// 完全访问会话校验失败仅中止后续写入动作并如实保留 unknown 回执，不伪装工作区目录身份失效；
			// 错误文本经脱敏清理，不向模型回显宿主路径或原始凭证。
			return fmt.Errorf("完全访问授权校验未通过，写入结果未完全确认: %s", storage.DiagnosticErrorText(scopeErr))
		}
	}
	return fileWriteAfterUnknown(err)
}

func writeVersion(v gitdiff.FileVersion) string {
	if v.Missing {
		return "missing"
	}
	if v.Cause != nil || v.Unavailable != "" {
		return "unverified"
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(v.Text)))
}

func rejectWriteConflict(ctx context.Context, path string, v gitdiff.FileVersion) (string, error) {
	tools.ReportWriteConflict(ctx, path, writeVersion(v))
	return "", fmt.Errorf("%w: %w", tools.ErrToolRejected, gitdiff.ErrWriteConflict)
}

func hashOpenFile(file *os.File) (string, error) {
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func hashWrittenFile(root *os.Root, path string, expected os.FileInfo) (string, error) {
	file, err := root.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", err
	}
	if expected == nil || !os.SameFile(expected, info) {
		return "", errors.New("追加后目标文件身份发生变化")
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// hashWrittenFileAfterAppend 指向追加后的回执哈希计算，供测试确定性注入 file_receipt 失败（生产恒为 hashWrittenFile）。
var hashWrittenFileAfterAppend = hashWrittenFile

// NewFileWrite 创建 file_write 工具（高风险）：覆盖或追加写文件，自动创建父目录。
func NewFileWrite(workspace string) (tool.InvokableTool, error) {
	return NewFileWriteWithRecorder(workspace, nil, nil)
}

// NewFileWriteWithRecorder 创建文件写入工具，并在成功写入后登记 Run 相关文件证据。
func NewFileWriteWithRecorder(workspace string, recordFile func(context.Context, *storage.RunFile) error, saveOriginal func(string) (string, error)) (tool.InvokableTool, error) {
	return utils.InferTool("file_write", "创建、覆盖、追加或局部替换工作区文件。修改已有文本时优先用非空 oldText 和 content 做唯一局部替换，保留本轮快照；创建、覆盖或追加时省略 oldText，传空字符串也按未提供处理。oldText 不可为 null；大文件、二进制或受保护类型使用流式指纹复核版本，不退化为无保护覆盖。", func(ctx context.Context, in fileWriteInput) (string, error) {
		tools.ReportToolNotStarted(ctx, tools.EffectEvidence{Summary: "写入未启动"})
		target, err := tools.OpenFileToolPath(ctx, "file_write", workspace, in.Path)
		if err != nil {
			if errors.Is(err, tools.ErrWorkspaceIdentity) {
				return "", err
			}
			if errors.Is(err, tools.ErrToolRejected) {
				return rejectFileWrite(ctx, "path_rejected", "", err)
			}
			// 路径越界、符号链接/Junction、目录解析失败等仅拒绝本次写入（仍不访问该路径），不升级为 scope 停轮。
			return rejectFileWrite(ctx, "path_resolve_failed", "", errors.New("目标路径无法在工作区内安全解析，请改用工作区内普通相对路径"))
		}
		defer target.Close()
		if err := ctx.Err(); err != nil {
			return "", fileWriteNotStarted(err)
		}
		rc, _ := tools.RunContextFrom(ctx)
		tracked := recordFile != nil && rc != nil && rc.RunID != "" && !target.IsHostPath()
		rejectionPath := ""
		if !target.IsHostPath() {
			rejectionPath = target.DisplayPath(target.Relative)
		}
		if target.IsAdditionalRoot() {
			return rejectFileWrite(ctx, "additional_root_read_only", target.DisplayPath(target.Relative), workspacepkg.ErrWorkspaceRootReadOnly)
		}
		var version gitdiff.FileVersion
		normalizedMatch := false
		if in.OldText != nil && (in.Append || *in.OldText == "") {
			return rejectFileWrite(ctx, "invalid_arguments", rejectionPath, errors.New("局部替换仅支持普通工作区文件，oldText 不能为空或与 append 同用"))
		}
		retryVersion := tools.WriteRetryVersion(ctx)
		if tracked || in.OldText != nil || retryVersion != "" || !target.IsHostPath() {
			version = gitdiff.ReadVersion(target.Root, target.Relative)
		} else if _, err := target.Root.Lstat(target.Relative); err == nil {
			version.Missing = false
		} else if errors.Is(err, os.ErrNotExist) {
			version.Missing = true
		} else {
			return "", fileWriteNotStarted(fmt.Errorf("inspect file: %w", err))
		}
		if retryVersion != "" && retryVersion != writeVersion(version) {
			return rejectWriteConflict(ctx, rejectionPath, version)
		}
		if in.OldText == nil && !version.Missing && version.Unavailable != "" && !target.IsHostPath() {
			if errors.Is(version.Cause, gitdiff.ErrUnsafePath) {
				return rejectFileWrite(ctx, "unsafe_target", rejectionPath, errors.New("目标路径逃逸出工作区"))
			}
			if version.Unavailable == "unavailable" {
				return rejectFileWrite(ctx, "unsafe_target", rejectionPath, errors.New("目标不是可安全覆盖的普通文件"))
			}
		}
		if in.OldText != nil {
			if version.Cause != nil {
				if errors.Is(version.Cause, gitdiff.ErrUnsafePath) {
					return rejectFileWrite(ctx, "unsafe_original_path", rejectionPath, errors.New("原文目标路径逃逸出工作区"))
				}
				tools.ReportToolNotStarted(ctx, tools.EffectEvidence{Summary: "原文读取失败，写入未启动", Path: rejectionPath})
				return "", fileWriteNotStarted(fmt.Errorf("读取原文失败: %w", version.Cause))
			}
			if version.Missing {
				return rejectFileWrite(ctx, "original_missing", rejectionPath, errors.New("原文不存在，局部替换已取消"))
			}
			if version.Unavailable == "unavailable" {
				return rejectFileWrite(ctx, "unsafe_original_type", rejectionPath, errors.New("原文不是可安全读取的普通文件"))
			}
			if version.Unavailable != "" {
				return rejectFileWrite(ctx, "original_"+version.Unavailable, rejectionPath, fmt.Errorf("原文不可用于局部替换（%s）", version.Unavailable))
			}
			updated, normalized, err := replaceUniqueText(version.Text, *in.OldText, in.Content)
			switch {
			case errors.Is(err, errOldTextEmpty):
				return rejectFileWrite(ctx, "old_text_empty", rejectionPath, err)
			case errors.Is(err, errOldTextNotFound):
				return rejectFileWrite(ctx, "old_text_not_found", rejectionPath, fmt.Errorf("%w，请读取文件后提供唯一的 oldText", err))
			case errors.Is(err, errOldTextAmbiguous):
				return rejectFileWrite(ctx, "old_text_ambiguous", rejectionPath, fmt.Errorf("%w，请扩大 oldText 的上下文", err))
			case err != nil:
				return "", fileWriteNotStarted(fmt.Errorf("局部替换失败: %w", err))
			}
			normalizedMatch = normalized
			in.Content = updated
		}
		if tools.WriteConflict(ctx) && in.OldText == nil {
			if in.Append || version.Missing || version.Unavailable != "" {
				return rejectWriteConflict(ctx, rejectionPath, version)
			}
			currentHash := sha256.Sum256([]byte(version.Text))
			desiredHash := sha256.Sum256([]byte(in.Content))
			if currentHash != desiredHash {
				return rejectWriteConflict(ctx, rejectionPath, version)
			}
			receipt := tools.EffectEvidence{Summary: "内容已与预期一致，无需写入", Path: rejectionPath, SHA256: hex.EncodeToString(desiredHash[:]), NoOp: true}
			tools.ReportToolEffect(ctx, storage.TaskOperationSucceeded, receipt)
			return "内容已与预期一致，无需写入", nil
		}

		needsDirectVersionCheck := !version.Missing && !in.Append && (target.IsHostPath() || version.Unavailable != "")
		flag := os.O_WRONLY | os.O_CREATE | os.O_TRUNC
		if in.Append {
			flag = os.O_WRONLY | os.O_CREATE | os.O_APPEND
		}
		if version.Missing && retryVersion == "" {
			flag |= os.O_EXCL
		}
		if target.IsFullAccess() {
			flag &^= os.O_TRUNC
		}
		if needsDirectVersionCheck {
			flag &^= os.O_WRONLY | os.O_TRUNC
			flag |= os.O_RDWR
		}
		useAtomicOverwrite := !in.Append && retryVersion == "" && !version.Missing && version.Unavailable == "" && !target.IsHostPath()
		var expectedHash string
		if useAtomicOverwrite && version.Unavailable == "" {
			digest := sha256.Sum256([]byte(version.Text))
			expectedHash = hex.EncodeToString(digest[:])
		} else if needsDirectVersionCheck {
			if in.OldText != nil {
				digest := sha256.Sum256([]byte(version.Text))
				expectedHash = hex.EncodeToString(digest[:])
			} else {
				fingerprint, err := fingerprintFile(target.Root, target.Relative)
				if err != nil {
					return "", fileWriteNotStarted(fmt.Errorf("核验宿主文件版本: %w", err))
				}
				expectedHash = fingerprint.sum
			}
		}
		var reservation *gitdiff.WriteReservation
		if tracked {
			switch {
			case in.OldText != nil:
				reservation, err = rc.Writes.CaptureLocalEdit(target.Relative, version, in.Content, saveOriginal)
			default:
				reservation, err = rc.Writes.CaptureWrite(target.Relative, version, in.Content, in.Append, saveOriginal)
			}
			if err != nil {
				switch {
				case errors.Is(err, gitdiff.ErrWriteConflict):
					return rejectWriteConflict(ctx, rejectionPath, version)
				case errors.Is(err, gitdiff.ErrSnapshotLimit):
					return rejectFileWrite(ctx, "snapshot_limit", rejectionPath, err)
				default:
					tools.ReportToolNotStarted(ctx, tools.EffectEvidence{Summary: "写入证据准备失败", Path: rejectionPath})
					return "", tools.NewOperationEvidenceError(tools.OperationEvidenceFileSnapshot, "", err)
				}
			}
		}
		notStarted := func(err error) (string, error) {
			reservation.Abort()
			return "", fileWriteNotStarted(err)
		}
		if retryVersion != "" {
			// 快照保存可能耗时。写入前再次验证获准的版本，避免以旧确认覆盖后来的编辑。
			current := gitdiff.ReadVersion(target.Root, target.Relative)
			if retryVersion != writeVersion(current) {
				reservation.Abort()
				return rejectWriteConflict(ctx, rejectionPath, current)
			}
			if current.Missing {
				flag |= os.O_EXCL
			} else {
				// 先验证实际打开的文件句柄，不能在打开时就截断被并发替换的目标。
				flag &^= os.O_CREATE | os.O_TRUNC | os.O_WRONLY
				flag |= os.O_RDWR
			}
		}
		unknownReported := false
		reportUnknown := func() {
			if unknownReported {
				return
			}
			tools.ReportToolEffect(ctx, storage.TaskOperationUnknown, tools.EffectEvidence{Summary: "文件操作已发起，结果待核验", Path: rejectionPath})
			unknownReported = true
		}
		if retryVersion == "" || version.Missing {
			if err := target.Root.MkdirAll(filepath.Dir(target.Relative), 0o755); err != nil {
				return notStarted(fmt.Errorf("create dir: %w", err))
			}
		}
		if err := ctx.Err(); err != nil {
			return notStarted(err)
		}

		var n int
		var writtenInfo os.FileInfo
		evidencePath := filepath.ToSlash(target.Relative)
		if useAtomicOverwrite {
			outcome, commitErr := commitExistingFile(ctx, target.Root, target.Relative, in.Content, expectedHash, reportUnknown)
			switch outcome {
			case fileCommitCommitted:
				n = len(in.Content)
			case fileCommitNotCommitted:
				if errors.Is(commitErr, gitdiff.ErrWriteConflict) {
					reservation.Abort()
					return rejectWriteConflict(ctx, rejectionPath, gitdiff.ReadVersion(target.Root, target.Relative))
				}
				reservation.Abort()
				tools.ReportToolNotStarted(ctx, tools.EffectEvidence{Summary: "写入未启动", Path: rejectionPath})
				return "", fileWriteNotStarted(commitErr)
			default:
				return "", fileWriteAfterUnknown(commitErr)
			}
		} else {
			f, err := target.Root.OpenFile(target.Relative, flag, 0o644)
			if err != nil {
				return notStarted(fmt.Errorf("open file: %w", err))
			}
			closeHandle := target.TrackHandle(ctx, f)
			defer func() { _ = closeHandle() }()
			if expectedHash != "" {
				actualHash, err := hashOpenFile(f)
				if err != nil {
					return notStarted(fmt.Errorf("核对写入前版本: %w", err))
				}
				if actualHash != expectedHash {
					// 句柄复核拒绝同样必须释放写前预留：首次写入若遗留 pending 占位，会把本 Run 后续该路径写入全部误判为冲突。
					// 冲突版本记录当前实际盘面而非已过期的 expectedHash，保证后续冲突恢复核对的是最新版本。
					reservation.Abort()
					if !target.IsHostPath() {
						return rejectWriteConflict(ctx, rejectionPath, gitdiff.ReadVersion(target.Root, target.Relative))
					}
					return "", fmt.Errorf("%w: %w", tools.ErrToolRejected, gitdiff.ErrWriteConflict)
				}
				if _, err := f.Seek(0, io.SeekStart); err != nil {
					return notStarted(fmt.Errorf("定位写入文件: %w", err))
				}
			}
			if version.Missing || (!target.IsFullAccess() && !in.Append && retryVersion == "") {
				reportUnknown()
			}
			truncated := false
			if retryVersion != "" && !version.Missing {
				info, err := f.Stat()
				if err != nil {
					return notStarted(fmt.Errorf("核对重试文件: %w", err))
				}
				if !info.Mode().IsRegular() {
					reservation.Abort()
					return rejectFileWrite(ctx, "retry_target_not_regular", rejectionPath, errors.New("重试目标不是普通文件"))
				}
				h := sha256.New()
				if _, err := io.Copy(h, io.LimitReader(f, int64(len(version.Text))+1)); err != nil {
					return notStarted(fmt.Errorf("核对写入版本: %w", err))
				}
				actual, err := target.Root.Lstat(target.Relative)
				if err != nil || !os.SameFile(info, actual) || hex.EncodeToString(h.Sum(nil)) != retryVersion {
					reservation.Abort()
					return rejectWriteConflict(ctx, rejectionPath, gitdiff.ReadVersion(target.Root, target.Relative))
				}
				if err := ctx.Err(); err != nil {
					return notStarted(err)
				}
				if !in.Append {
					if _, err := f.Seek(0, io.SeekStart); err != nil {
						return notStarted(fmt.Errorf("定位重试文件: %w", err))
					}
					reportUnknown()
					if err := f.Truncate(0); err != nil {
						return "", fileWriteAfterEffectError(ctx, fmt.Errorf("重试截断文件: %w", err))
					}
					truncated = true
				}
			}
			if target.IsFullAccess() {
				info, err := f.Stat()
				if err != nil {
					if unknownReported {
						return "", fileWriteAfterEffectError(ctx, fmt.Errorf("inspect file: %w", err))
					}
					return notStarted(fmt.Errorf("inspect file: %w", err))
				}
				if !info.Mode().IsRegular() {
					if unknownReported {
						return "", fileWriteAfterEffectError(ctx, errors.New("只支持写入普通文件"))
					}
					return notStarted(errors.New("只支持写入普通文件"))
				}
				evidencePath, err = target.EvidencePath(f, rc.Workspace)
				if err != nil {
					if unknownReported {
						return "", fileWriteAfterEffectError(ctx, fmt.Errorf("核验实际写入路径: %w", err))
					}
					return notStarted(fmt.Errorf("核验实际写入路径: %w", err))
				}
				if err := ctx.Err(); err != nil {
					if unknownReported {
						return "", err
					}
					return notStarted(err)
				}
				if !in.Append && !truncated {
					reportUnknown()
					if err := f.Truncate(0); err != nil {
						return "", fileWriteAfterEffectError(ctx, fmt.Errorf("truncate: %w", err))
					}
				}
			}
			if err := ctx.Err(); err != nil {
				if !unknownReported {
					return notStarted(err)
				}
				return "", err
			}
			reportUnknown()
			n, err = f.WriteString(in.Content)
			if err == nil && n != len(in.Content) {
				err = io.ErrShortWrite
			}
			if err != nil {
				return "", fileWriteAfterEffectError(ctx, fmt.Errorf("write: %w", err))
			}
			writtenInfo, err = f.Stat()
			if err != nil {
				return "", fileWriteAfterEffectError(ctx, fmt.Errorf("stat written file: %w", err))
			}
			if err := f.Sync(); err != nil {
				return "", fileWriteAfterEffectError(ctx, fmt.Errorf("sync file: %w", err))
			}
			if err := closeHandle(); err != nil {
				return "", fileWriteAfterEffectError(ctx, fmt.Errorf("close file: %w", err))
			}
		}
		patch := gitdiff.FilePatch{State: "excluded"}
		if reservation != nil {
			patch = reservation.Commit()
		}
		receipt := tools.EffectEvidence{Summary: "文件写入完成", Path: evidencePath, SHA256: patch.AfterHash}
		if receipt.SHA256 == "" {
			if in.Append {
				hash, hashErr := hashWrittenFileAfterAppend(target.Root, target.Relative, writtenInfo)
				if hashErr != nil {
					tools.ReportToolEffect(ctx, storage.TaskOperationUnknown, tools.EffectEvidence{Summary: "追加已执行但回执哈希计算失败", Path: evidencePath})
					return "", tools.NewOperationEvidenceError(tools.OperationEvidenceFileReceipt, "", hashErr)
				}
				receipt.SHA256 = hash
			} else {
				digest := sha256.Sum256([]byte(in.Content))
				receipt.SHA256 = hex.EncodeToString(digest[:])
			}
		}
		tools.ReportToolEffect(ctx, storage.TaskOperationSucceeded, receipt)
		// 真实写入落盘后立即递增写序号（放在 recordFile 之前，避免变更面板降级提前返回漏记）；
		// no-op 分支未发生真实写入，不递增序号，写后读取仍以最后一次真实写入为界。
		if rc != nil && !target.IsHostPath() && rc.ObserveTaskFileWrite != nil {
			rc.ObserveTaskFileWrite(target.Relative)
		}

		if rc != nil && rc.RunID != "" {
			change := tools.RunFileChange{
				Path: evidencePath, Source: "file_write", State: patch.State,
				Added: patch.Added, Removed: patch.Removed, Recorded: recordFile != nil,
			}
			if recordFile != nil {
				recordCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
				defer cancel()
				if err := recordFile(recordCtx, &storage.RunFile{
					RunID: rc.RunID, WorkspacePath: rc.Workspace, RelativePath: evidencePath, Source: "file_write",
					DiffState: patch.State, Diff: patch.Content, Added: patch.Added, Removed: patch.Removed,
					BeforeHash: patch.BeforeHash, AfterHash: patch.AfterHash,
				}); err != nil {
					// run_files 只是变更面板展示记录；写入本身已成功且回执已报 Succeeded，不得反杀 Run 伪装 file_receipt 失败。
					if rc.Logger != nil {
						rc.Logger.Warn("file_write.record_file_degraded",
							zap.String("error", storage.DiagnosticErrorText(err)),
							zap.Strings("error_chain", storage.DiagnosticErrorChain(err, 6)),
						)
					}
					if !target.IsHostPath() {
						change.State, change.Added, change.Removed, change.Recorded = "unrecorded", 0, 0, false
						tools.NotifyRunFileChanged(ctx, change)
					}
					return fmt.Sprintf("文件写入已完成（%d 字节），但变更面板记录暂不可用（不影响已写入的文件内容）。", len(in.Content)), nil
				}
			}
			if !target.IsHostPath() {
				tools.NotifyRunFileChanged(ctx, change)
			}
		}

		action := "已写入"
		if in.Append {
			action = "已追加"
		} else if in.OldText != nil {
			action = "已替换"
		}
		detail := ""
		if normalizedMatch {
			detail = "，换行兼容匹配"
		}
		return fmt.Sprintf("%s %s（%d 字节%s）", action, evidencePath, n, detail), nil
	})
}
