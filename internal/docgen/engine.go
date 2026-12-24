package docgen

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"
)

// Engine 是文档生成领域门面；只保存不可变配置，不持有请求级可变状态。
type Engine struct {
	cfg           Config
	pdfBackends   []PDFBackend
	irPDFBackends []IRPDFBackend
	pptxBackends  []PPTXBackend
}

// NewEngine 构造领域门面；不启动子进程、不访问网络、不检查工作区。
func NewEngine(cfg Config) *Engine {
	backends := append([]PDFBackend(nil), cfg.PDFBackends...)
	if cfg.PDFBackends == nil && cfg.Runner != nil {
		backends = []PDFBackend{NewLibreOfficeBackend(cfg.LibreOfficePath, cfg.Runner)}
	}
	irBackends := append([]IRPDFBackend(nil), cfg.IRPDFBackends...)
	if cfg.IRPDFBackends == nil && cfg.Runner != nil {
		irBackends = []IRPDFBackend{NewReportLabBackend(cfg.PythonPath, cfg.Runner)}
	}
	pptxBackends := append([]PPTXBackend(nil), cfg.PPTXBackends...)
	if cfg.PPTXBackends == nil && cfg.Runner != nil {
		pptxBackends = []PPTXBackend{NewPythonPPTXBackend(cfg.PythonPath, cfg.Runner)}
	}
	return &Engine{cfg: cfg, pdfBackends: backends, irPDFBackends: irBackends, pptxBackends: pptxBackends}
}

type preparedRequest struct {
	document *DocumentIR
	workbook *WorkbookIR
	deck     *DeckIR
	theme    Theme
	refs     AssetRefs
}

func (e *Engine) prepareRequest(ctx context.Context, req RenderRequest) (*preparedRequest, error) {
	if err := checkContext(ctx); err != nil {
		return nil, err
	}
	if !oneOf(string(req.Format), string(FormatDOCX), string(FormatXLSX), string(FormatPDF), string(FormatPPTX), string(FormatMarkdown), string(FormatHTML), string(FormatTXT)) {
		return nil, validationError(Issue{Path: "format", Code: "unsupported", Message: "不支持的输出格式"})
	}
	if req.FallbackFormat != "" && (req.Format != FormatPDF || req.FallbackFormat != FormatDOCX) {
		return nil, validationError(Issue{Path: "fallbackFormat", Code: "invalid_value", Message: "fallbackFormat 仅能在 format=pdf 时设为 docx"})
	}
	if req.Template != "" {
		switch req.Format {
		case FormatDOCX, FormatPDF:
			if !isBuiltinTemplate(req.Template) {
				if err := validateRelativeAssetPath(req.Template); err != nil || !strings.EqualFold(pathExt(req.Template), ".docx") {
					return nil, validationError(Issue{Path: "template", Code: "invalid_path", Message: "用户模板必须是工作区内 .docx 相对路径"})
				}
			}
		case FormatXLSX:
			if !oneOf(req.Template, "", "default", "compact") {
				return nil, validationError(Issue{Path: "template", Code: "unsupported", Message: "XLSX 模板只支持 default/compact"})
			}
		case FormatPPTX:
			if req.Template != "default" {
				return nil, validationError(Issue{Path: "template", Code: "unsupported", Message: "PPTX 模板只支持 default"})
			}
		default:
			return nil, validationError(Issue{Path: "template", Code: "unsupported", Message: "该格式不支持模板"})
		}
	}
	if len(req.TemplateBytes) > MaxTemplateBytes {
		return nil, validationError(Issue{Path: "template", Code: "too_large", Message: "模板文件超过 20 MiB"})
	}
	prepared := &preparedRequest{}
	if req.Format == FormatXLSX {
		if len(req.RawDocument) > 0 || len(req.RawDeck) > 0 {
			return nil, validationError(Issue{Path: "document", Code: "unsupported", Message: "XLSX 只能传 workbook"})
		}
		if len(req.RawWorkbook) == 0 {
			return nil, validationError(Issue{Path: "workbook", Code: "missing_field", Message: "XLSX 缺少 workbook"})
		}
		if len(req.RawWorkbook) > MaxInlineJSONBytes {
			return nil, validationError(Issue{Path: "workbook", Code: "too_large", Message: "workbook JSON 超过 256 KiB"})
		}
		workbook, err := decodeWorkbook(req.RawWorkbook)
		if err != nil {
			return nil, validationError(Issue{Path: "workbook", Code: "invalid_json", Message: "workbook JSON 无效或包含未知字段：" + err.Error()})
		}
		if issues := validateWorkbook(workbook); len(issues) > 0 {
			return nil, validationError(issues...)
		}
		prepared.workbook = workbook
	} else if req.Format == FormatPPTX {
		if len(req.RawDocument) > 0 || len(req.RawWorkbook) > 0 {
			return nil, validationError(Issue{Path: "deck", Code: "unsupported", Message: "PPTX 只能传 deck"})
		}
		if len(req.RawDeck) == 0 {
			return nil, validationError(Issue{Path: "deck", Code: "missing_field", Message: "缺少 deck"})
		}
		if len(req.RawDeck) > MaxInlineJSONBytes {
			return nil, validationError(Issue{Path: "deck", Code: "too_large", Message: "deck JSON 超过 256 KiB"})
		}
		deck, err := decodeDeck(req.RawDeck)
		if err != nil {
			return nil, validationError(Issue{Path: "deck", Code: "invalid_json", Message: "deck JSON 无效或包含未知字段：" + err.Error()})
		}
		if issues := ValidateDeck(deck); len(issues) > 0 {
			return nil, validationError(issues...)
		}
		prepared.deck = deck
	} else {
		if len(req.RawWorkbook) > 0 || len(req.RawDeck) > 0 {
			return nil, validationError(Issue{Path: "document", Code: "unsupported", Message: "文档格式只能传 document"})
		}
		if len(req.RawDocument) == 0 {
			return nil, validationError(Issue{Path: "document", Code: "missing_field", Message: "缺少 document"})
		}
		if len(req.RawDocument) > MaxInlineJSONBytes {
			return nil, validationError(Issue{Path: "document", Code: "too_large", Message: "document JSON 超过 256 KiB"})
		}
		document, err := decodeDocument(req.RawDocument)
		if err != nil {
			return nil, validationError(Issue{Path: "document", Code: "invalid_json", Message: "document JSON 无效或包含未知字段：" + err.Error()})
		}
		if issues := validateDocument(document); len(issues) > 0 {
			return nil, validationError(issues...)
		}
		prepared.document = document
	}
	themeName := req.Template
	if (req.Format == FormatXLSX || req.Format == FormatPPTX) && themeName == "" {
		themeName = "default"
	}
	theme, ok := builtinTheme(themeName)
	if !ok {
		theme, _ = builtinTheme("default")
	}
	prepared.theme = theme
	prepared.refs = collectAssetRefs(req, prepared.document, prepared.workbook, prepared.deck)
	return prepared, nil
}

// ValidateInput 做无写入副作用的输入校验；可选 PDF/PPTX 后端会做轻量可用性探测。
func (e *Engine) ValidateInput(ctx context.Context, req RenderRequest) error {
	if _, err := e.prepareRequest(ctx, req); err != nil {
		return err
	}
	if req.Format == FormatPDF && req.FallbackFormat == "" {
		backend, err := e.availablePDFBackend(ctx)
		if err != nil {
			return err
		}
		if backend == nil {
			irBackend, err := e.availableIRPDFBackend(ctx)
			if err != nil {
				return err
			}
			if irBackend == nil {
				return fmt.Errorf("%w: 当前环境未检测到 LibreOffice 或 Python ReportLab，无法生成 PDF", ErrBackendUnavailable)
			}
		}
	}
	if req.Format == FormatPPTX {
		backend, err := e.availablePPTXBackend(ctx)
		if err != nil {
			return err
		}
		if backend == nil {
			return fmt.Errorf("%w: 当前环境未检测到 Python python-pptx，无法生成 PPTX", ErrBackendUnavailable)
		}
	}
	return nil
}

// RequiredAssets 在通过 ValidateInput 后提取需要的素材路径；纯函数、不读磁盘。
func (e *Engine) RequiredAssets(req RenderRequest) (AssetRefs, error) {
	prepared, err := e.prepareRequest(context.Background(), req)
	if err != nil {
		return AssetRefs{}, err
	}
	return prepared.refs, nil
}

// Render 在内存中完成渲染与自验，不触碰用户工作区目标路径。
func (e *Engine) Render(ctx context.Context, req RenderRequest, assets []Asset) (*Output, error) {
	prepared, err := e.prepareRequest(ctx, req)
	if err != nil {
		return nil, err
	}
	values, issues, err := validateAssets(ctx, assets, prepared.refs, prepared.document, prepared.workbook, prepared.deck)
	if err != nil {
		return nil, err
	}
	if len(issues) > 0 {
		return nil, validationError(issues...)
	}
	if prepared.refs.TemplatePath != "" && len(req.TemplateBytes) == 0 {
		return nil, validationError(Issue{Path: "template", Code: "missing_field", Message: "缺少用户模板字节"})
	}
	if prepared.workbook != nil {
		if _, err := validateCSVBudgets(ctx, prepared.workbook, values); err != nil {
			return nil, validationError(Issue{Path: "workbook.csv", Code: "invalid_asset", Message: err.Error()})
		}
	}
	var output *Output
	if req.Format == FormatPDF {
		output, err = e.renderPDF(ctx, req, prepared, values)
	} else if req.Format == FormatPPTX {
		output, err = e.renderPPTX(ctx, req, prepared, values)
	} else {
		switch req.Format {
		case FormatDOCX:
			output, err = renderDOCX(ctx, req, prepared.document, prepared.theme, values)
		case FormatXLSX:
			output, err = renderXLSX(ctx, req, prepared.workbook, prepared.theme, values)
		case FormatMarkdown:
			output, err = renderMarkdown(ctx, req, prepared.document)
		case FormatHTML:
			output, err = renderHTML(ctx, req, prepared.document, values)
		case FormatTXT:
			output, err = renderTXT(ctx, req, prepared.document)
		default:
			err = fmt.Errorf("%w: %s", ErrBackendUnavailable, req.Format)
		}
	}
	if err != nil {
		return nil, err
	}
	if output == nil {
		return nil, renderError("empty output", nil)
	}
	if output.Format != req.Format {
		allowedFallback := req.Format == FormatPDF && req.FallbackFormat == FormatDOCX && output.Format == FormatDOCX && output.Report.Degraded
		if !allowedFallback {
			return nil, renderError("renderer returned unexpected format", nil)
		}
	}
	if output.Report.Renderer == "" {
		return nil, renderError("renderer name missing", nil)
	}
	if output.Report.Stats == nil {
		output.Report.Stats = make(map[string]int)
	}
	if output.Report.RequestedFormat == "" {
		output.Report.RequestedFormat = string(req.Format)
	}
	if output.Report.ActualFormat == "" {
		output.Report.ActualFormat = string(output.Format)
	}
	if len(output.Bytes) == 0 {
		return nil, renderError("empty output", nil)
	}
	if outputTooLarge(output.Bytes) {
		return nil, renderError("output exceeds 150 MiB", nil)
	}
	if !utf8.Valid(output.Bytes) && (output.Format == FormatMarkdown || output.Format == FormatHTML || output.Format == FormatTXT) {
		return nil, renderError("text output is not UTF-8", nil)
	}
	if output.Format == FormatHTML && (!strings.Contains(string(output.Bytes), "<html") || !strings.Contains(string(output.Bytes), "</html>")) {
		return nil, renderError("HTML output is incomplete", nil)
	}
	return output, nil
}

func (e *Engine) availableIRPDFBackend(ctx context.Context) (IRPDFBackend, error) {
	if err := checkContext(ctx); err != nil {
		return nil, err
	}
	for _, backend := range e.irPDFBackends {
		if backend == nil {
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

func (e *Engine) availablePPTXBackend(ctx context.Context) (PPTXBackend, error) {
	if err := checkContext(ctx); err != nil {
		return nil, err
	}
	for _, backend := range e.pptxBackends {
		if backend == nil {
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

func pathExt(value string) string {
	index := strings.LastIndexAny(value, ".")
	if index < 0 {
		return ""
	}
	return value[index:]
}
