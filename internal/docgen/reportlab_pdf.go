package docgen

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

//go:embed scripts/reportlab_pdf.py
var reportLabPDFScript []byte

// IRPDFBackend 直接消费已校验的 DocumentIR；产物格式与页数由 Engine 统一自验。
type IRPDFBackend interface {
	ID() string
	Available(context.Context) bool
	ConvertIR(context.Context, RenderRequest, *DocumentIR, map[string]Asset, string) (string, []Issue, error)
}

// ReportLabBackend 通过隔离 Python 进程渲染 IR，不经过 DOCX 中间转换。
type ReportLabBackend struct {
	python *PythonRuntime
}

var _ IRPDFBackend = (*ReportLabBackend)(nil)

// NewReportLabBackend 构造可选 ReportLab 后端，并复用同一受管 Python 运行时。
func NewReportLabBackend(pathOverride string, runner CommandRunner) *ReportLabBackend {
	return &ReportLabBackend{python: NewPythonRuntime(pathOverride, runner)}
}

// ID 返回稳定的后端标识，用于 Report.BackendUsed。
func (b *ReportLabBackend) ID() string { return "reportlab" }

// Available 惰性验证 Python 与 reportlab 模块，结果缓存 30 秒。
func (b *ReportLabBackend) Available(ctx context.Context) bool {
	return b != nil && b.python != nil && b.python.Available(ctx, "reportlab")
}

// ConvertIR 将内嵌脚本与 IR 写入受信临时文件，并以绝对素材路径调用 Python。
// 错误只暴露固定类别；stdout/stderr、宿主路径与素材内容不会进入错误或警告。
func (b *ReportLabBackend) ConvertIR(ctx context.Context, req RenderRequest, document *DocumentIR, assets map[string]Asset, outDir string) (string, []Issue, error) {
	if err := checkContext(ctx); err != nil {
		return "", nil, err
	}
	if document == nil {
		return "", nil, validationError(Issue{Path: "document", Code: "missing_field", Message: "缺少 document"})
	}
	if b == nil || b.python == nil {
		return "", nil, newReportLabPDFError(ErrBackendUnavailable, "ReportLab 运行时未装配", nil)
	}
	available, err := b.python.available(ctx, "reportlab")
	if err != nil {
		return "", nil, err
	}
	if !available {
		return "", nil, newReportLabPDFError(ErrBackendUnavailable, "Python 或 reportlab 模块不可用", nil)
	}
	if strings.TrimSpace(outDir) == "" {
		return "", nil, validationError(Issue{Path: "format", Code: "invalid_value", Message: "PDF 输出目录不能为空"})
	}
	absoluteOutDir, err := filepath.Abs(outDir)
	if err != nil {
		return "", nil, newReportLabPDFError(ErrBackendUnavailable, "ReportLab 输出目录不可用", err)
	}
	workDir := filepath.Dir(absoluteOutDir)
	assetDir := filepath.Join(workDir, "in", "assets")
	if err := os.MkdirAll(absoluteOutDir, 0o700); err != nil {
		return "", nil, newReportLabPDFError(ErrBackendUnavailable, "ReportLab 输出目录不可用", err)
	}
	if err := os.MkdirAll(assetDir, 0o700); err != nil {
		return "", nil, newReportLabPDFError(ErrBackendUnavailable, "ReportLab 素材目录不可用", err)
	}

	assetPaths, err := writeReportLabAssets(assetDir, assets)
	if err != nil {
		return "", nil, err
	}
	scriptPath, err := writeReportLabTempFile(workDir, ".walle-reportlab-script-*.py", reportLabPDFScript)
	if err != nil {
		return "", nil, newReportLabPDFError(ErrBackendUnavailable, "ReportLab 脚本不可用", err)
	}
	defer func() { _ = os.Remove(scriptPath) }()

	input := reportLabPDFInput{Document: document, Assets: assetPaths}
	inputBytes, err := json.Marshal(input)
	if err != nil {
		return "", nil, newReportLabPDFError(ErrValidation, "ReportLab 输入无效", err)
	}
	inputPath, err := writeReportLabTempFile(workDir, ".walle-reportlab-input-*.json", inputBytes)
	if err != nil {
		return "", nil, newReportLabPDFError(ErrBackendUnavailable, "ReportLab 输入文件不可用", err)
	}
	defer func() { _ = os.Remove(inputPath) }()

	outputPath := filepath.Join(absoluteOutDir, "output.pdf")
	_, _, exitCode, runErr := b.python.Run(ctx, "reportlab", scriptPath, inputPath, outputPath)
	if ctxErr := checkContext(ctx); ctxErr != nil {
		return "", nil, ctxErr
	}
	if runErr != nil {
		if errors.Is(runErr, context.DeadlineExceeded) {
			return "", nil, &PDFBackendTimeoutError{Cause: runErr}
		}
		if errors.Is(runErr, exec.ErrNotFound) || isPDFStartError(runErr) {
			return "", nil, runErr
		}
		return "", nil, &pdfConvertError{ExitCode: exitCode, CauseKind: "runner_error", Cause: runErr}
	}
	if exitCode != 0 {
		return "", nil, &pdfConvertError{ExitCode: exitCode, CauseKind: "nonzero_exit"}
	}
	return outputPath, reportLabWarnings(req, document), nil
}

type reportLabPDFInput struct {
	Document *DocumentIR       `json:"document"`
	Assets   map[string]string `json:"assets"`
}

func writeReportLabAssets(assetDir string, assets map[string]Asset) (map[string]string, error) {
	paths := make([]string, 0, len(assets))
	for assetPath := range assets {
		paths = append(paths, assetPath)
	}
	sort.Strings(paths)
	result := make(map[string]string, len(paths))
	for index, assetPath := range paths {
		normalized := normalizeAssetPath(assetPath)
		if err := validateRelativeAssetPath(normalized); err != nil {
			return nil, validationError(Issue{Path: "assets", Code: "invalid_path", Message: "素材路径必须是工作区内相对路径"})
		}
		if _, exists := result[normalized]; exists {
			return nil, validationError(Issue{Path: "assets", Code: "duplicate", Message: "素材路径重复"})
		}
		name := fmt.Sprintf("%04d-%s", index+1, safeReportLabAssetName(assetPath))
		absolutePath := filepath.Join(assetDir, name)
		if err := os.WriteFile(absolutePath, assets[assetPath].Bytes, 0o600); err != nil {
			return nil, newReportLabPDFError(ErrBackendUnavailable, "ReportLab 素材写入失败", err)
		}
		result[normalized] = absolutePath
	}
	return result, nil
}

func safeReportLabAssetName(assetPath string) string {
	base := path.Base(strings.ReplaceAll(assetPath, `\`, "/"))
	var builder strings.Builder
	for _, char := range base {
		if char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || char == '.' || char == '_' || char == '-' {
			builder.WriteRune(char)
		} else {
			builder.WriteByte('_')
		}
	}
	name := strings.Trim(builder.String(), ".")
	if name == "" {
		name = "asset"
	}
	if len(name) > 64 {
		name = name[:64]
	}
	return name
}

func writeReportLabTempFile(dir, pattern string, data []byte) (string, error) {
	file, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return "", err
	}
	filePath := file.Name()
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		_ = os.Remove(filePath)
		return "", err
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(filePath)
		return "", err
	}
	return filePath, nil
}

func reportLabWarnings(req RenderRequest, document *DocumentIR) []Issue {
	warnings := []Issue{{
		Path:    "format",
		Code:    "pdf_reportlab_layout",
		Message: "ReportLab 采用简化排版；复杂分页、表格与图表样式可能与其他渲染器存在差异",
	}}
	if strings.TrimSpace(req.Template) != "" {
		warnings = append(warnings, Issue{
			Path:    "template",
			Code:    "pdf_reportlab_template_ignored",
			Message: "ReportLab PDF 后端不使用 DOCX 模板；如需模板样式请使用 LibreOffice 或直接生成 DOCX",
		})
	}
	for index, block := range document.Blocks {
		if block.Type != "chart" || block.Chart == nil {
			continue
		}
		if !isASCIIChartText(block.Chart.Title) || chartHasNonASCII(block.Chart) {
			warnings = append(warnings, Issue{
				Path:    fmt.Sprintf("document.blocks[%d].chart", index),
				Code:    "chart_label_fallback",
				Message: "中文图表标签以 C1/S1 编号呈现，完整名称与数值见紧邻数据表",
			})
		}
	}
	return warnings
}

// reportLabPDFError 在保留底层错误链的同时，确保错误文本只包含固定类别。
type reportLabPDFError struct {
	Sentinel error
	Message  string
	Cause    error
}

func (e *reportLabPDFError) Error() string {
	if e == nil || e.Sentinel == nil {
		return ErrRenderFailed.Error()
	}
	return e.Sentinel.Error() + ": " + e.Message
}

func (e *reportLabPDFError) Unwrap() []error {
	if e == nil {
		return []error{ErrRenderFailed}
	}
	result := []error{e.Sentinel}
	if e.Cause != nil {
		result = append(result, e.Cause)
	}
	return result
}

func newReportLabPDFError(sentinel error, message string, cause error) error {
	return &reportLabPDFError{Sentinel: sentinel, Message: message, Cause: cause}
}
