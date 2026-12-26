package builtin

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"walle-agent/internal/docgen"
	"walle-agent/internal/gitdiff"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
	"go.uber.org/zap"
)

type documentRenderInput struct {
	Path           string          `json:"path" jsonschema_description:"目标文件相对工作区路径（含文件名），如 output/项目周报.docx；扩展名须与 format 一致，md 可用 .md"`
	Format         string          `json:"format" jsonschema_description:"输出格式：docx（Word）、xlsx（Excel）、md（Markdown）、html（网页）、txt（纯文本）、pdf（PDF，优先 LibreOffice，可选 Python ReportLab）、pptx（PowerPoint，需要 Python python-pptx）"`
	Title          string          `json:"title,omitempty" jsonschema_description:"文档元数据与产物面板标题；留空取 document.meta.title 或从文件名推导；不会自动插入正文标题"`
	Template       string          `json:"template,omitempty" jsonschema_description:"docx 可用内置主题 default / report-cn / compact，或工作区内 .docx 样式模板相对路径；xlsx 可用 default / compact；pptx 可用 default；其他格式留空"`
	Document       json.RawMessage `json:"document,omitempty" jsonschema_description:"DocumentIR JSON 对象，用于 docx/md/html/txt/pdf；与 workbook/deck 二选一"`
	Workbook       json.RawMessage `json:"workbook,omitempty" jsonschema_description:"WorkbookIR JSON 对象，仅用于 xlsx；与 document/deck 二选一"`
	Deck           json.RawMessage `json:"deck,omitempty" jsonschema_description:"DeckIR JSON 对象，仅用于 pptx；含 schemaVersion:1、size 和 slides；与 document/workbook 二选一"`
	Overwrite      bool            `json:"overwrite,omitempty" jsonschema_description:"目标已存在时是否允许覆盖（默认 false）；覆盖始终经过 CAS 指纹复核"`
	FallbackFormat string          `json:"fallbackFormat,omitempty" jsonschema_description:"可选，仅 format=pdf 时可用：填 docx 表示无 PDF 转换能力时改交付同内容的 docx"`
	PreviewInPanel *bool           `json:"previewInPanel,omitempty" jsonschema_description:"是否同步到右侧产物面板（仅 md/html）；html 默认 true，md 默认 false"`
}

type documentArtifactCreator func(ctx context.Context, conversationID, runID, artifactType, title, content string) (string, error)

// DocumentRender 持有只读引擎与交付回调；所有请求状态均在单次调用栈内。
type DocumentRender struct {
	workspace      string
	engine         *docgen.Engine
	recordFile     func(context.Context, *storage.RunFile) error
	createArtifact documentArtifactCreator
}

// NewDocumentRender 创建文档生成工具；渲染在内存/系统临时目录完成，目标写入由 CAS 提交器统一执行。
func NewDocumentRender(workspace string, engine *docgen.Engine, recordFile func(context.Context, *storage.RunFile) error, createArtifact documentArtifactCreator) (tool.InvokableTool, error) {
	if engine == nil {
		return nil, errors.New("document engine is required")
	}
	renderer := &DocumentRender{workspace: workspace, engine: engine, recordFile: recordFile, createArtifact: createArtifact}
	return utils.InferTool("document_render", "生成 Word、Excel、Markdown、HTML、TXT、PDF 或 PowerPoint 文档。传入结构化 DocumentIR/WorkbookIR/DeckIR；文件写入工作区相对路径并纳入交付证据。PDF 优先使用 LibreOffice，可选 Python ReportLab，并可显式降级为 DOCX；PPTX 需要可选 Python python-pptx。", func(ctx context.Context, in documentRenderInput) (string, error) {
		return renderer.render(ctx, in)
	})
}

func (r *DocumentRender) render(ctx context.Context, in documentRenderInput) (string, error) {
	rc, ok := tools.RunContextFrom(ctx)
	if !ok || rc == nil {
		tools.ReportToolNotStarted(ctx, tools.EffectEvidence{Summary: "缺少对话上下文，文档未生成"})
		return "生成失败：工具缺少对话上下文。", nil
	}
	target, err := tools.OpenFileToolPath(ctx, "document_render", r.workspace, in.Path)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", ctxErr
		}
		return documentNotStarted(ctx, "path_unavailable", "", "生成失败：无法安全定位目标路径，请使用工作区内相对路径后重试。"), nil
	}
	defer target.Close()
	if target.IsAdditionalRoot() || target.IsHostPath() {
		return documentNotStarted(ctx, "unsafe_target", "", "生成失败：document_render 只允许写入主工作区内的相对路径。"), nil
	}

	req := docgen.RenderRequest{
		Format: docgen.Format(in.Format), Title: in.Title, Template: in.Template,
		RawDocument: in.Document, RawWorkbook: in.Workbook, RawDeck: in.Deck, FallbackFormat: docgen.Format(in.FallbackFormat),
	}
	refs, err := r.engine.RequiredAssets(req)
	if err != nil {
		return documentNotStarted(ctx, "invalid_arguments", "", "生成失败："+documentRenderErrorText(err)+"。请修正参数后重试。"), nil
	}
	assets, templateBytes, err := readDocumentAssets(ctx, r.workspace, refs)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", ctxErr
		}
		return documentNotStarted(ctx, "asset_unavailable", "", "生成失败："+documentRenderErrorText(err)+"。请确认素材仍在工作区后重试或调整路径。"), nil
	}
	req.TemplateBytes = templateBytes
	output, err := r.engine.Render(ctx, req, assets)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", ctxErr
		}
		reason := "render_failed"
		switch {
		case errors.Is(err, docgen.ErrValidation):
			reason = "invalid_asset"
		case errors.Is(err, docgen.ErrTemplateInvalid):
			reason = "invalid_asset"
		case errors.Is(err, docgen.ErrBackendUnavailable):
			reason = "backend_unavailable"
			if req.Format == docgen.FormatPDF {
				reason = "pdf_unavailable"
			} else if req.Format == docgen.FormatPPTX {
				reason = "pptx_unavailable"
			}
		case errors.Is(err, docgen.ErrPDFBackendTimeout):
			reason = "pdf_timeout"
		case errors.Is(err, docgen.ErrPPTXBackendTimeout):
			reason = "pptx_timeout"
		case errors.Is(err, docgen.ErrPDFConvertFailed):
			reason = "pdf_convert_failed"
		case errors.Is(err, docgen.ErrPPTXConvertFailed):
			reason = "pptx_convert_failed"
		}
		logDocumentDiagnostic(rc, reason, err)
		return documentNotStarted(ctx, reason, "", "生成失败："+documentRenderErrorText(err)+"。请修正素材或调整内容后重试。"), nil
	}

	actualRel := target.Relative
	if output.Format != req.Format {
		actualRel = strings.TrimSuffix(actualRel, filepath.Ext(actualRel)) + ".docx"
	}
	actualRel = filepath.Clean(actualRel)
	existed, baseHash, err := inspectDocumentTarget(target.Root, actualRel)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", ctxErr
		}
		return documentNotStarted(ctx, "unsafe_target", filepath.ToSlash(actualRel), "生成失败：目标路径不是可安全写入的普通文件。请换一个文件名后重试。"), nil
	}
	if existed && !in.Overwrite {
		return documentNotStarted(ctx, "target_exists", filepath.ToSlash(actualRel), "生成失败：目标文件已存在。请换一个文件名，或确认覆盖后设置 overwrite=true。"), nil
	}

	beforeCommit := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if rc.ValidateWorkspace != nil {
			return rc.ValidateWorkspace(ctx)
		}
		return nil
	}
	evidencePath := filepath.ToSlash(actualRel)
	tools.ReportToolEffect(ctx, storage.TaskOperationUnknown, tools.EffectEvidence{
		Summary: "文档提交已发起，结果待核验", Path: evidencePath, Reason: "commit_started",
	})
	outcome, commitErr := commitBytesFile(ctx, target.Root, actualRel, output.Bytes, existed, baseHash, beforeCommit)
	if outcome == fileCommitCommitted {
		return r.finishCommitted(ctx, rc, in, output, evidencePath, baseHash)
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		if outcome == fileCommitNotCommitted {
			tools.ReportToolNotStarted(ctx, tools.EffectEvidence{Summary: "文档写入未启动", Path: evidencePath, Reason: "canceled"})
		}
		return "", ctxErr
	}
	if errors.Is(commitErr, tools.ErrWorkspaceIdentity) {
		if outcome == fileCommitNotCommitted {
			tools.ReportToolNotStarted(ctx, tools.EffectEvidence{Summary: "工作区目录身份已变化，文档未写入", Path: evidencePath, Reason: "workspace_identity_changed"})
		}
		return "", commitErr
	}
	if outcome == fileCommitUnknown {
		logDocumentDiagnostic(rc, "commit_outcome_unknown", commitErr)
		tools.ReportToolEffect(ctx, storage.TaskOperationUnknown, tools.EffectEvidence{
			Summary: "文档写入结果未能确认", Path: evidencePath, Reason: "commit_outcome_unknown",
		})
		return "文档写入结果未能确认，目标可能已更新也可能未变。请先查看目标文件确认现状；如需重新生成请换一个新文件名，不要直接假定已成功交付。", nil
	}
	if outcome == fileCommitNotCommitted {
		reason := "write_staging_failed"
		message := "生成失败：文档暂存或落盘失败，目标文件未改变。请确认目录可写且文件未被占用后重试。"
		if errors.Is(commitErr, gitdiff.ErrWriteConflict) {
			reason = "target_changed"
			message = "目标文件在生成期间被其他程序修改，本次未覆盖。请确认后重新生成或换一个文件名。"
		}
		logDocumentDiagnostic(rc, reason, commitErr)
		return documentNotStarted(ctx, reason, evidencePath, message), nil
	}
	return documentNotStarted(ctx, "write_staging_failed", evidencePath, "生成失败：文档写入未能完成，请确认目标路径后重试。"), nil
}

func (r *DocumentRender) finishCommitted(ctx context.Context, rc *tools.RunContext, in documentRenderInput, output *docgen.Output, evidencePath, baseHash string) (string, error) {
	digest := sha256.Sum256(output.Bytes)
	afterHash := hex.EncodeToString(digest[:])
	summary := "文档已生成"
	if output.Report.Degraded {
		summary = "已生成文档（PDF 降级为 DOCX）"
	}
	tools.ReportToolEffect(ctx, storage.TaskOperationSucceeded, tools.EffectEvidence{
		Summary: summary, Path: evidencePath, SHA256: afterHash,
	})
	recorded := r.recordFile != nil
	if r.recordFile != nil && rc.RunID != "" {
		recordCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := r.recordFile(recordCtx, &storage.RunFile{
			RunID: rc.RunID, WorkspacePath: rc.Workspace, RelativePath: evidencePath,
			Source: "document_render", DiffState: "excluded", BeforeHash: baseHash, AfterHash: afterHash,
		}); err != nil {
			recorded = false
			// run_files 仅为变更面板展示记录；文档已成功落盘且已上报 Succeeded 回执，记录失败只降级不反杀 Run。
			logDocumentDiagnostic(rc, "record_file_degraded", err)
			output.Report.Warnings = append(output.Report.Warnings, docgen.Issue{
				Path: "recordFile", Code: "record_file_degraded", Message: "文件已生成成功，但变更记录同步暂不可用，可直接打开工作区文件",
			})
		}
	}
	if rc.RunID != "" {
		state := "excluded"
		if !recorded {
			state = "unrecorded"
		}
		tools.NotifyRunFileChanged(ctx, tools.RunFileChange{
			Path: evidencePath, Source: "document_render", State: state, Recorded: recorded,
		})
	}

	title := strings.TrimSpace(in.Title)
	if title == "" && len(in.Document) > 0 {
		var document struct {
			Meta struct {
				Title string `json:"title"`
			} `json:"meta"`
		}
		if json.Unmarshal(in.Document, &document) == nil {
			title = strings.TrimSpace(document.Meta.Title)
		}
	}
	if title == "" {
		title = strings.TrimSuffix(filepath.Base(evidencePath), filepath.Ext(evidencePath))
	}
	artifactID := ""
	if documentPreviewEnabled(in.PreviewInPanel, output.Format) && output.ArtifactType != "" {
		if len(output.PreviewText) > 2<<20 {
			output.Report.Warnings = append(output.Report.Warnings, docgen.Issue{Path: "previewInPanel", Code: "preview_too_large", Message: "文档预览内容超过 2 MiB，已跳过产物面板同步，可直接打开工作区文件"})
		} else if r.createArtifact != nil {
			createCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			id, err := r.createArtifact(createCtx, rc.ConversationID, rc.RunID, output.ArtifactType, title, output.PreviewText)
			cancel()
			if err != nil {
				logDocumentArtifactDiagnostic(rc, err)
				output.Report.Warnings = append(output.Report.Warnings, docgen.Issue{Path: "previewInPanel", Code: "artifact_sync_failed", Message: "文件已生成成功，但同步到产物面板失败，可直接打开工作区文件"})
			} else {
				artifactID = id
			}
		}
	}
	return documentSuccessText(output, evidencePath, artifactID), nil
}

func documentNotStarted(ctx context.Context, reason, path, message string) string {
	tools.ReportToolNotStarted(ctx, tools.EffectEvidence{Summary: "文档生成未启动", Reason: reason, Path: path})
	return message
}

func logDocumentDiagnostic(rc *tools.RunContext, reason string, err error) {
	if rc == nil || rc.Logger == nil || err == nil {
		return
	}
	rootCause := storage.DiagnosticErrorText(err)
	if errors.Is(err, docgen.ErrValidation) {
		rootCause = "validation_failed"
	} else if errors.Is(err, docgen.ErrTemplateInvalid) {
		rootCause = "template_invalid"
	}
	rc.Logger.Warn("document.render_failed",
		zap.String("cause_kind", reason),
		zap.Strings("error_chain", storage.DiagnosticErrorChain(err, 6)),
		zap.String("root_cause", rootCause),
	)
}

func logDocumentArtifactDiagnostic(rc *tools.RunContext, err error) {
	if rc == nil || rc.Logger == nil || err == nil {
		return
	}
	rc.Logger.Debug("document.artifact_sync_failed",
		zap.Strings("error_chain", storage.DiagnosticErrorChain(err, 6)),
		zap.String("root_cause", storage.DiagnosticErrorText(err)),
	)
}

func documentPreviewEnabled(explicit *bool, format docgen.Format) bool {
	if explicit != nil {
		return *explicit && (format == docgen.FormatMarkdown || format == docgen.FormatHTML)
	}
	return format == docgen.FormatHTML
}

func documentSuccessText(output *docgen.Output, path, artifactID string) string {
	typeName := documentTypeLabel(output.Format)
	size := fmt.Sprintf("%.1f KB", float64(len(output.Bytes))/1024)
	details := []string{size}
	if pages := output.Report.Stats["pages"]; pages > 0 {
		details = append(details, fmt.Sprintf("%d 页", pages))
	}
	if slides := output.Report.Stats["slides"]; slides > 0 {
		details = append(details, fmt.Sprintf("%d 页幻灯片", slides))
	}
	if blocks := output.Report.Stats["blocks"]; blocks > 0 {
		details = append(details, fmt.Sprintf("%d 个内容块", blocks))
	}
	if tables := output.Report.Stats["tables"]; tables > 0 {
		details = append(details, fmt.Sprintf("%d 张表格", tables))
	}
	if output.Report.Degraded {
		reason := "PDF 转换失败"
		if len(output.Report.Warnings) > 0 && output.Report.Warnings[0].Code == "pdf_fallback" {
			reason = output.Report.Warnings[0].Message
		}
		first := fmt.Sprintf("%s：%s（%s）", reason, path, strings.Join(details, "、"))
		lines := []string{first}
		if artifactID != "" {
			lines = append(lines, "已在右侧产物面板创建预览产物 artifactId="+artifactID)
		}
		lines = append(lines, "交付证据失效时请使用 overwrite=true 重新生成后再提交完成。")
		return strings.Join(lines, "\n")
	}
	first := fmt.Sprintf("已生成%s：%s（%s）", typeName, path, strings.Join(details, "、"))
	lines := []string{first}
	if artifactID != "" {
		lines = append(lines, "已在右侧产物面板创建预览产物 artifactId="+artifactID)
	}
	if len(output.Report.Warnings) > 0 {
		lines = append(lines, fmt.Sprintf("注意 %d 项提示：", len(output.Report.Warnings)))
		for index, warning := range output.Report.Warnings {
			if index >= 5 {
				lines = append(lines, fmt.Sprintf("另有 %d 项提示未展开。", len(output.Report.Warnings)-5))
				break
			}
			lines = append(lines, fmt.Sprintf("%d) %s", index+1, warning.Message))
		}
	}
	lines = append(lines, "交付证据失效时请使用 overwrite=true 重新生成后再提交完成。")
	return strings.Join(lines, "\n")
}

func documentTypeLabel(format docgen.Format) string {
	switch format {
	case docgen.FormatDOCX:
		return "Word 文档"
	case docgen.FormatXLSX:
		return "Excel 工作簿"
	case docgen.FormatPDF:
		return "PDF 文档"
	case docgen.FormatPPTX:
		return "PowerPoint 演示文稿"
	case docgen.FormatMarkdown:
		return "Markdown 文档"
	case docgen.FormatHTML:
		return "HTML 文档"
	case docgen.FormatTXT:
		return "TXT 文档"
	default:
		return "文档"
	}
}

func documentRenderErrorText(err error) string {
	if err == nil {
		return "未知错误"
	}
	var validation *docgen.ValidationError
	if errors.As(err, &validation) {
		parts := make([]string, 0, len(validation.Issues))
		for index, issue := range validation.Issues {
			if index >= 20 {
				parts = append(parts, fmt.Sprintf("另有 %d 项问题未展开", len(validation.Issues)-20))
				break
			}
			if issue.Path != "" {
				parts = append(parts, issue.Path+": "+issue.Message)
			} else {
				parts = append(parts, issue.Message)
			}
		}
		if len(parts) > 0 {
			return strings.Join(parts, "；")
		}
		return "文档参数或素材校验失败"
	}
	switch {
	case errors.Is(err, docgen.ErrBackendUnavailable):
		return "当前环境缺少所需的可选文档后端，请安装 LibreOffice 或配置 Python ReportLab/python-pptx 后重试"
	case errors.Is(err, docgen.ErrPDFBackendTimeout):
		return "PDF 转换超时，请稍后重试或改用 docx"
	case errors.Is(err, docgen.ErrPPTXBackendTimeout):
		return "PPTX 转换超时，请稍后重试"
	case errors.Is(err, docgen.ErrPDFConvertFailed):
		return "PDF 转换失败或产物无效，请稍后重试或改用 docx"
	case errors.Is(err, docgen.ErrPPTXConvertFailed):
		return "PPTX 转换失败或产物无效，请稍后重试"
	case errors.Is(err, docgen.ErrTemplateInvalid):
		return "模板无效（可能损坏、包含宏/主动内容或关系不安全）"
	case errors.Is(err, docgen.ErrRenderFailed):
		return "文档渲染或自验失败"
	default:
		return "文档生成失败"
	}
}

func readDocumentAssets(ctx context.Context, workspace string, refs docgen.AssetRefs) ([]docgen.Asset, []byte, error) {
	if len(refs.ImagePaths) > docgen.MaxImages {
		return nil, nil, errors.New("图片引用数量超过上限")
	}
	assets := make([]docgen.Asset, 0, len(refs.ImagePaths)+len(refs.CSVPaths))
	var templateBytes []byte
	if refs.TemplatePath != "" {
		data, err := readDocumentAsset(ctx, workspace, refs.TemplatePath, docgen.MaxTemplateBytes)
		if err != nil {
			return nil, nil, err
		}
		templateBytes = data
	}
	imageBytes := int64(0)
	for _, imagePath := range refs.ImagePaths {
		data, err := readDocumentAsset(ctx, workspace, imagePath, docgen.MaxImageBytes)
		if err != nil {
			return nil, nil, err
		}
		imageBytes += int64(len(data))
		if imageBytes > docgen.MaxImageTotalBytes {
			return nil, nil, errors.New("图片总字节超过上限")
		}
		assets = append(assets, docgen.Asset{Path: imagePath, Bytes: data})
	}
	csvBytes := int64(0)
	for _, csvPath := range refs.CSVPaths {
		data, err := readDocumentAsset(ctx, workspace, csvPath, docgen.MaxCSVFileBytes)
		if err != nil {
			return nil, nil, err
		}
		csvBytes += int64(len(data))
		if csvBytes > docgen.MaxCSVTotalBytes {
			return nil, nil, errors.New("CSV 总字节超过上限")
		}
		assets = append(assets, docgen.Asset{Path: csvPath, Bytes: data, ContentType: "text/csv"})
	}
	return assets, templateBytes, nil
}

func readDocumentAsset(ctx context.Context, workspace, rel string, maxBytes int64) ([]byte, error) {
	target, err := tools.OpenFileToolPath(ctx, "document_render", workspace, rel)
	if err != nil {
		return nil, fmt.Errorf("素材 %s 不可用", filepath.ToSlash(rel))
	}
	defer target.Close()
	if target.IsAdditionalRoot() || target.IsHostPath() {
		return nil, fmt.Errorf("素材 %s 不在主工作区", filepath.ToSlash(rel))
	}
	if err := checkDocumentPathComponents(target.Root, target.Relative, false); err != nil {
		return nil, fmt.Errorf("素材 %s 不是可安全读取的普通文件", filepath.ToSlash(rel))
	}
	lstat, err := target.Root.Lstat(target.Relative)
	if err != nil || !lstat.Mode().IsRegular() {
		return nil, fmt.Errorf("素材 %s 不存在或不是普通文件", filepath.ToSlash(rel))
	}
	if lstat.Size() < 0 || lstat.Size() > maxBytes {
		return nil, fmt.Errorf("素材 %s 超过大小上限", filepath.ToSlash(rel))
	}
	file, err := target.Root.Open(target.Relative)
	if err != nil {
		return nil, fmt.Errorf("素材 %s 无法读取", filepath.ToSlash(rel))
	}
	info, statErr := file.Stat()
	if statErr != nil || !info.Mode().IsRegular() || !os.SameFile(lstat, info) {
		_ = file.Close()
		return nil, fmt.Errorf("素材 %s 读取时身份发生变化", filepath.ToSlash(rel))
	}
	data, readErr := io.ReadAll(io.LimitReader(file, maxBytes+1))
	closeErr := file.Close()
	if readErr != nil {
		return nil, fmt.Errorf("素材 %s 读取失败", filepath.ToSlash(rel))
	}
	if closeErr != nil {
		return nil, fmt.Errorf("素材 %s 关闭失败", filepath.ToSlash(rel))
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("素材 %s 超过大小上限", filepath.ToSlash(rel))
	}
	return data, nil
}

func inspectDocumentTarget(root *os.Root, rel string) (bool, string, error) {
	if err := checkDocumentPathComponents(root, filepath.Dir(rel), true); err != nil {
		return false, "", err
	}
	info, err := root.Lstat(rel)
	if errors.Is(err, os.ErrNotExist) {
		return false, "", nil
	}
	if err != nil {
		return false, "", err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return false, "", errors.New("target is not a regular file")
	}
	fingerprint, err := fingerprintFile(root, rel)
	if err != nil {
		return false, "", err
	}
	return true, fingerprint.sum, nil
}

func checkDocumentPathComponents(root *os.Root, rel string, allowMissingFinal bool) error {
	if rel == "" || rel == "." {
		return nil
	}
	clean := filepath.Clean(rel)
	if !filepath.IsLocal(clean) {
		return errors.New("path escapes workspace")
	}
	parts := strings.Split(clean, string(filepath.Separator))
	current := ""
	for index, part := range parts {
		current = filepath.Join(current, part)
		info, err := root.Lstat(current)
		if err != nil {
			if allowMissingFinal && errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return errors.New("symbolic links are not allowed")
		}
		if index < len(parts)-1 && !info.IsDir() {
			return errors.New("parent path is not a directory")
		}
	}
	return nil
}

func validateDocumentPathLength(path string) error {
	if utf8.RuneCountInString(path) > 240 {
		return errors.New("path 长度不能超过 240 字符")
	}
	for _, segment := range strings.FieldsFunc(path, func(r rune) bool { return r == '/' || r == '\\' }) {
		if utf8.RuneCountInString(segment) > 100 {
			return errors.New("path 单个段长度不能超过 100 字符")
		}
	}
	return nil
}
