package docgen

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/ledongthuc/pdf"
)

type pdfTempDirProvider interface {
	pdfTempDir(context.Context) (string, error)
}

func (e *Engine) availablePDFBackend(ctx context.Context) (PDFBackend, error) {
	if err := checkContext(ctx); err != nil {
		return nil, err
	}
	for _, backend := range e.pdfBackends {
		if backend == nil || !backend.SupportsInput(FormatDOCX) {
			continue
		}
		available := backend.Available(ctx)
		if err := checkContext(ctx); err != nil {
			return nil, err
		}
		if available {
			return backend, nil
		}
	}
	return nil, nil
}

func (e *Engine) renderPDF(ctx context.Context, req RenderRequest, prepared *preparedRequest, values map[string]Asset) (*Output, error) {
	backend, err := e.availablePDFBackend(ctx)
	if err != nil {
		return nil, err
	}
	if backend == nil {
		irBackend, err := e.availableIRPDFBackend(ctx)
		if err != nil {
			return nil, err
		}
		if irBackend == nil {
			if req.FallbackFormat != FormatDOCX {
				return nil, fmt.Errorf("%w: 当前环境未检测到 LibreOffice 或 Python ReportLab，无法生成 PDF", ErrBackendUnavailable)
			}
			docx, err := renderDOCX(ctx, req, prepared.document, prepared.theme, values)
			if err != nil {
				return nil, err
			}
			return pdfFallbackOutput(docx, "无可用 PDF 转换后端"), nil
		}
		return e.renderIRPDF(ctx, req, prepared, values, irBackend)
	}

	docxRequest := req
	docxRequest.Format = FormatDOCX
	docxRequest.FallbackFormat = ""
	docx, err := renderDOCX(ctx, docxRequest, prepared.document, prepared.theme, values)
	if err != nil {
		return nil, err
	}

	workDir, err := newPDFWorkDir(ctx, backend)
	if err != nil {
		return pdfFailureOrFallback(ctx, req, docx, err, "无可用 PDF 转换后端")
	}
	defer func() { _ = os.RemoveAll(workDir) }()
	for _, name := range []string{"in", "out", "profile"} {
		if err := os.Mkdir(filepath.Join(workDir, name), 0o700); err != nil {
			return pdfFailureOrFallback(ctx, req, docx, fmt.Errorf("%w: 无法创建 PDF 临时目录", ErrBackendUnavailable), "无可用 PDF 转换后端")
		}
	}
	inputPath := filepath.Join(workDir, "in", "input.docx")
	if err := writePDFInput(inputPath, docx.Bytes); err != nil {
		return pdfFailureOrFallback(ctx, req, docx, fmt.Errorf("%w: 无法写入 PDF 转换输入", ErrBackendUnavailable), "无可用 PDF 转换后端")
	}

	outPDFPath, err := backend.Convert(ctx, inputPath, filepath.Join(workDir, "out"))
	if err != nil {
		return pdfFailureOrFallback(ctx, req, docx, err, "PDF 转换失败")
	}
	pdfBytes, pages, err := readAndInspectPDF(outPDFPath)
	if err != nil {
		return pdfFailureOrFallback(ctx, req, docx, err, "PDF 转换失败")
	}
	if err := checkContext(ctx); err != nil {
		return nil, err
	}

	report := docx.Report
	report.RequestedFormat = string(FormatPDF)
	report.ActualFormat = string(FormatPDF)
	report.Renderer = backend.ID() + "-pdf"
	report.BackendUsed = backend.ID()
	report.Degraded = false
	report.Stats = copyIntMap(docx.Report.Stats)
	report.Stats["pages"] = pages
	return &Output{
		Bytes:  pdfBytes,
		Format: FormatPDF,
		Report: report,
	}, nil
}

func (e *Engine) renderIRPDF(ctx context.Context, req RenderRequest, prepared *preparedRequest, values map[string]Asset, backend IRPDFBackend) (*Output, error) {
	workDir, err := newPDFWorkDir(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(workDir) }()
	for _, name := range []string{"in", "out"} {
		if err := os.Mkdir(filepath.Join(workDir, name), 0o700); err != nil {
			return nil, fmt.Errorf("%w: 无法创建 PDF 临时目录", ErrBackendUnavailable)
		}
	}
	outPDFPath, warnings, err := backend.ConvertIR(ctx, req, prepared.document, values, filepath.Join(workDir, "out"))
	if err != nil {
		if ctxErr := checkContext(ctx); ctxErr != nil {
			return nil, ctxErr
		}
		if req.FallbackFormat == FormatDOCX {
			docx, renderErr := renderDOCX(ctx, req, prepared.document, prepared.theme, values)
			if renderErr != nil {
				return nil, renderErr
			}
			return pdfFallbackOutput(docx, "PDF 转换失败"), nil
		}
		return nil, err
	}
	pdfBytes, pages, err := readAndInspectPDF(outPDFPath)
	if err != nil {
		if ctxErr := checkContext(ctx); ctxErr != nil {
			return nil, ctxErr
		}
		if req.FallbackFormat == FormatDOCX {
			docx, renderErr := renderDOCX(ctx, req, prepared.document, prepared.theme, values)
			if renderErr != nil {
				return nil, renderErr
			}
			return pdfFallbackOutput(docx, "PDF 转换失败"), nil
		}
		return nil, err
	}
	if err := checkContext(ctx); err != nil {
		return nil, err
	}
	stats := documentRenderStats(prepared.document)
	stats["pages"] = pages
	return &Output{
		Bytes:  pdfBytes,
		Format: FormatPDF,
		Report: Report{
			RequestedFormat: string(FormatPDF), ActualFormat: string(FormatPDF),
			Renderer: backend.ID() + "-pdf", BackendUsed: backend.ID(), Stats: stats, Warnings: warnings,
		},
	}, nil
}

func documentRenderStats(document *DocumentIR) map[string]int {
	stats := map[string]int{"blocks": len(document.Blocks)}
	for _, block := range document.Blocks {
		switch block.Type {
		case "table":
			stats["tables"]++
		case "image":
			stats["images"]++
		case "chart":
			stats["charts"]++
		}
	}
	return stats
}

func newPDFWorkDir(ctx context.Context, backend PDFBackend) (string, error) {
	if provider, ok := backend.(pdfTempDirProvider); ok {
		return provider.pdfTempDir(ctx)
	}
	workDir, err := os.MkdirTemp("", "walle-pdf-*")
	if err != nil {
		return "", fmt.Errorf("%w: 无法创建 PDF 临时目录", ErrBackendUnavailable)
	}
	return workDir, nil
}

func writePDFInput(path string, data []byte) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return err
	}
	return file.Close()
}

func readAndInspectPDF(path string) ([]byte, int, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, 0, fmt.Errorf("%w: PDF 产物缺失或不是常规文件", ErrPDFConvertFailed)
	}
	if info.Size() < 8 || info.Size() > MaxOutputBytes {
		return nil, 0, fmt.Errorf("%w: PDF 产物大小无效", ErrPDFConvertFailed)
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, 0, fmt.Errorf("%w: 无法读取 PDF 产物", ErrPDFConvertFailed)
	}
	data, readErr := io.ReadAll(io.LimitReader(file, MaxOutputBytes+1))
	closeErr := file.Close()
	if readErr != nil {
		return nil, 0, fmt.Errorf("%w: 无法读取 PDF 产物", ErrPDFConvertFailed)
	}
	if closeErr != nil {
		return nil, 0, fmt.Errorf("%w: 无法关闭 PDF 产物", ErrPDFConvertFailed)
	}
	if len(data) < 8 || len(data) > MaxOutputBytes || !bytes.HasPrefix(data, []byte("%PDF-")) {
		return nil, 0, fmt.Errorf("%w: PDF 产物格式无效", ErrPDFConvertFailed)
	}
	reader, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, 0, fmt.Errorf("%w: PDF 产物不可解析", ErrPDFConvertFailed)
	}
	pages := reader.NumPage()
	if pages <= 0 {
		return nil, 0, fmt.Errorf("%w: PDF 产物页数为 0", ErrPDFConvertFailed)
	}
	return data, pages, nil
}

func pdfFailureOrFallback(ctx context.Context, req RenderRequest, docx *Output, cause error, reason string) (*Output, error) {
	if err := checkContext(ctx); err != nil {
		return nil, err
	}
	if req.FallbackFormat == FormatDOCX {
		return pdfFallbackOutput(docx, reason), nil
	}
	return nil, cause
}

func pdfFallbackOutput(docx *Output, reason string) *Output {
	warning := Issue{
		Path:    "format",
		Code:    "pdf_fallback",
		Message: fmt.Sprintf("未生成 PDF（原因：%s），已改交付 DOCX 文件", reason),
	}
	docx.Report.RequestedFormat = string(FormatPDF)
	docx.Report.ActualFormat = string(FormatDOCX)
	docx.Report.Renderer = "builtin-docx"
	docx.Report.BackendUsed = ""
	docx.Report.Degraded = true
	docx.Report.Warnings = append([]Issue{warning}, docx.Report.Warnings...)
	return docx
}

func copyIntMap(source map[string]int) map[string]int {
	result := make(map[string]int, len(source)+1)
	for key, value := range source {
		result[key] = value
	}
	return result
}
