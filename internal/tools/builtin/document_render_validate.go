package builtin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"walle-agent/internal/docgen"
	"walle-agent/internal/tools"
)

// DocumentRenderValidator 在审批/journal 前完成纯参数、路径与素材可达性预检，不写文件也不读取大块素材内容。
type DocumentRenderValidator struct {
	workspace string
	engine    *docgen.Engine
}

// NewDocumentRenderValidator 构造文档工具准入校验器；PDF/PPTX 后端可用性由 Engine 轻量探测。
func NewDocumentRenderValidator(workspace string, engine *docgen.Engine) *DocumentRenderValidator {
	return &DocumentRenderValidator{workspace: workspace, engine: engine}
}

// ValidateInput 返回普通可修正错误，绝不包装 tools.ErrWorkspaceIdentity，以便守卫按零操作行拒绝。
func (v *DocumentRenderValidator) ValidateInput(ctx context.Context, argsJSON string) error {
	in, err := decodeDocumentRenderInput(argsJSON)
	if err != nil {
		return err
	}
	if v == nil || v.engine == nil {
		return errors.New("文档生成引擎未装配")
	}
	if err := validateDocumentRenderPath(in); err != nil {
		return err
	}
	req := docgen.RenderRequest{
		Format: docgen.Format(in.Format), Title: in.Title, Template: in.Template,
		RawDocument: in.Document, RawWorkbook: in.Workbook, RawDeck: in.Deck, FallbackFormat: docgen.Format(in.FallbackFormat),
	}
	if err := v.engine.ValidateInput(ctx, req); err != nil {
		return documentValidationError(err)
	}
	refs, err := v.engine.RequiredAssets(req)
	if err != nil {
		return documentValidationError(err)
	}
	if refs.TemplatePath != "" {
		if _, err := inspectDocumentAssetPath(ctx, v.workspace, refs.TemplatePath, docgen.MaxTemplateBytes); err != nil {
			return err
		}
	}
	if len(refs.ImagePaths) > docgen.MaxImages {
		return errors.New("图片引用数量超过上限")
	}
	imageBytes := int64(0)
	for _, imagePath := range refs.ImagePaths {
		size, err := inspectDocumentAssetPath(ctx, v.workspace, imagePath, docgen.MaxImageBytes)
		if err != nil {
			return err
		}
		imageBytes += size
		if imageBytes > docgen.MaxImageTotalBytes {
			return errors.New("图片总字节超过上限")
		}
	}
	csvBytes := int64(0)
	for _, csvPath := range refs.CSVPaths {
		size, err := inspectDocumentAssetPath(ctx, v.workspace, csvPath, docgen.MaxCSVFileBytes)
		if err != nil {
			return err
		}
		csvBytes += size
		if csvBytes > docgen.MaxCSVTotalBytes {
			return errors.New("CSV 总字节超过上限")
		}
	}
	return nil
}

func decodeDocumentRenderInput(argsJSON string) (documentRenderInput, error) {
	var input documentRenderInput
	decoder := json.NewDecoder(strings.NewReader(argsJSON))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		return input, fmt.Errorf("document_render 参数 JSON 无效: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return input, errors.New("document_render 参数只能包含一个 JSON 对象")
	}
	return input, nil
}

func validateDocumentRenderPath(input documentRenderInput) error {
	if input.Path == "" {
		return errors.New("path 不能为空")
	}
	if strings.ContainsRune(input.Path, 0) {
		return errors.New("path 包含非法空字符")
	}
	if strings.HasSuffix(input.Path, "/") || strings.HasSuffix(input.Path, "\\") {
		return errors.New("path 必须指向文件，不能以目录分隔符结尾")
	}
	if filepath.IsAbs(input.Path) || !filepath.IsLocal(input.Path) {
		return errors.New("path 必须是工作区内相对路径，不支持绝对路径或 .. 逃逸")
	}
	if err := validateDocumentPathLength(input.Path); err != nil {
		return err
	}
	format := docgen.Format(input.Format)
	extension := strings.ToLower(filepath.Ext(input.Path))
	validExtension := false
	switch format {
	case docgen.FormatDOCX:
		validExtension = extension == ".docx"
	case docgen.FormatXLSX:
		validExtension = extension == ".xlsx"
	case docgen.FormatPDF:
		validExtension = extension == ".pdf"
	case docgen.FormatPPTX:
		validExtension = extension == ".pptx"
	case docgen.FormatMarkdown:
		validExtension = extension == ".md" || extension == ".markdown"
	case docgen.FormatHTML:
		validExtension = extension == ".html" || extension == ".htm"
	case docgen.FormatTXT:
		validExtension = extension == ".txt"
	default:
		return errors.New("format 只支持 docx/xlsx/md/html/txt/pdf/pptx")
	}
	if !validExtension {
		return fmt.Errorf("path 扩展名与 format=%s 不一致", input.Format)
	}
	if input.FallbackFormat != "" && (format != docgen.FormatPDF || input.FallbackFormat != string(docgen.FormatDOCX)) {
		return errors.New("fallbackFormat 仅能在 format=pdf 时设为 docx")
	}
	if input.PreviewInPanel != nil && *input.PreviewInPanel && format != docgen.FormatMarkdown && format != docgen.FormatHTML {
		return errors.New("previewInPanel 仅支持 md/html")
	}
	return nil
}

func documentValidationError(err error) error {
	var validation *docgen.ValidationError
	if !errors.As(err, &validation) {
		return err
	}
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
	if len(parts) == 0 {
		return err
	}
	return fmt.Errorf("%w: %s", docgen.ErrValidation, strings.Join(parts, "；"))
}

func inspectDocumentAssetPath(ctx context.Context, workspace, rel string, maxBytes int64) (int64, error) {
	target, err := tools.OpenFileToolPath(ctx, "document_render", workspace, rel)
	if err != nil {
		return 0, fmt.Errorf("素材 %s 不可用，请确认其位于工作区且为普通文件", filepath.ToSlash(rel))
	}
	defer target.Close()
	if target.IsAdditionalRoot() || target.IsHostPath() {
		return 0, fmt.Errorf("素材 %s 不在主工作区", filepath.ToSlash(rel))
	}
	if err := checkDocumentPathComponents(target.Root, target.Relative, false); err != nil {
		return 0, fmt.Errorf("素材 %s 不是可安全读取的普通文件", filepath.ToSlash(rel))
	}
	info, err := target.Root.Lstat(target.Relative)
	if err != nil || !info.Mode().IsRegular() {
		return 0, fmt.Errorf("素材 %s 不存在或不是普通文件", filepath.ToSlash(rel))
	}
	if info.Size() < 0 || info.Size() > maxBytes {
		return 0, fmt.Errorf("素材 %s 超过大小上限", filepath.ToSlash(rel))
	}
	return info.Size(), nil
}
