// Package docgen 提供本地文档生成领域能力：结构化文档模型校验、多格式渲染与可选 PDF 转换。
// 渲染器只产出字节与自验报告，不直接写工作区目标文件，以保证目标落盘与交付证据由工具守卫层统一原子完成。
package docgen

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"
)

// Format 是受支持的输出格式标识。
type Format string

const (
	FormatDOCX     Format = "docx"
	FormatXLSX     Format = "xlsx"
	FormatPDF      Format = "pdf"
	FormatPPTX     Format = "pptx"
	FormatMarkdown Format = "md"
	FormatHTML     Format = "html"
	FormatTXT      Format = "txt"
)

// RenderRequest 是一次渲染的纯领域输入；Path 的最终解析与授权由工具层完成。
type RenderRequest struct {
	Format         Format          `json:"format"`
	Title          string          `json:"title,omitempty"`
	Template       string          `json:"template,omitempty"`
	TemplateBytes  []byte          `json:"-"`
	RawDocument    json.RawMessage `json:"document,omitempty"`
	RawWorkbook    json.RawMessage `json:"workbook,omitempty"`
	RawDeck        json.RawMessage `json:"deck,omitempty"`
	FallbackFormat Format          `json:"fallbackFormat,omitempty"`
}

// Asset 是渲染所需的只读二进制素材；Path 为相对工作区路径，Bytes 已由工具层安全读取并校验类型与大小。
type Asset struct {
	Path        string `json:"path"`
	Bytes       []byte `json:"-"`
	ContentType string `json:"contentType,omitempty"`
}

// Issue 是一条可定位的校验或渲染警告；Path 使用 JSON 风格路径方便模型修正。
type Issue struct {
	Path    string `json:"path"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Report 是渲染后自验报告，随工具结果返回模型，避免模型盲目宣称排版完美。
type Report struct {
	RequestedFormat string         `json:"requestedFormat"`
	ActualFormat    string         `json:"actualFormat"`
	Renderer        string         `json:"renderer"`
	Degraded        bool           `json:"degraded"`
	Stats           map[string]int `json:"stats"`
	Warnings        []Issue        `json:"warnings,omitempty"`
	BackendUsed     string         `json:"backendUsed,omitempty"`
}

// Output 是单次渲染成功的产物。
type Output struct {
	Bytes        []byte
	Format       Format
	ExtraFiles   map[string][]byte
	Report       Report
	PreviewText  string
	ArtifactType string
}

// CommandRunner 是受管子进程执行抽象；生产环境由 app 装配层实现。
type CommandRunner interface {
	Run(ctx context.Context, name string, args []string, workDir string, timeout time.Duration) (stdout string, stderr string, exitCode int, err error)
}

// PDFBackend 是可选 PDF 转换后端；新增后端只实现该接口并登记到 Engine。
type PDFBackend interface {
	ID() string
	Available(ctx context.Context) bool
	SupportsInput(format Format) bool
	Convert(ctx context.Context, srcPath, outDir string) (string, error)
}

// Config 是 Engine 的不可变配置，构造后不再修改，Engine 并发安全。
type Config struct {
	LibreOfficePath string
	PythonPath      string
	Runner          CommandRunner
	// PDFBackends 为 nil 且 Runner 非 nil 时自动装配 LibreOffice；非 nil 空切片显式禁用文件型 PDF 后端。
	PDFBackends []PDFBackend
	// IRPDFBackends 为 nil 且 Runner 非 nil 时自动装配 ReportLab；非 nil 空切片显式禁用 IR PDF 后端。
	IRPDFBackends []IRPDFBackend
	// PPTXBackends 为 nil 且 Runner 非 nil 时自动装配 python-pptx；非 nil 空切片显式禁用 PPTX 后端。
	PPTXBackends []PPTXBackend
}

// AssetRefs 是从已通过纯校验的 RenderRequest 中提取的外部素材相对路径清单。
type AssetRefs struct {
	TemplatePath string
	ImagePaths   []string
	CSVPaths     []string
}

// DocumentIR 是文档类格式的统一中间表示。
type DocumentIR struct {
	SchemaVersion int          `json:"schemaVersion"`
	Meta          DocumentMeta `json:"meta,omitempty"`
	Page          PageSpec     `json:"page,omitempty"`
	Blocks        []Block      `json:"blocks"`
}

// DocumentMeta 描述文档元数据；Title 不自动插入正文。
type DocumentMeta struct {
	Title    string   `json:"title,omitempty"`
	Author   string   `json:"author,omitempty"`
	Subject  string   `json:"subject,omitempty"`
	Keywords []string `json:"keywords,omitempty"`
	Date     string   `json:"date,omitempty"`
}

// PageSpec 描述页面与全局排版偏好。
type PageSpec struct {
	Size        string    `json:"size,omitempty"`
	Orientation string    `json:"orientation,omitempty"`
	MarginsCm   MarginsCm `json:"marginsCm,omitempty"`
	Header      string    `json:"header,omitempty"`
	Footer      string    `json:"footer,omitempty"`
	PageNumbers bool      `json:"pageNumbers,omitempty"`
	TOC         bool      `json:"toc,omitempty"`
}

// MarginsCm 描述四边页边距。
type MarginsCm struct {
	Top    float64 `json:"top,omitempty"`
	Bottom float64 `json:"bottom,omitempty"`
	Left   float64 `json:"left,omitempty"`
	Right  float64 `json:"right,omitempty"`
}

// Block 是扁平判别结构的文档块。
type Block struct {
	Type     string        `json:"type"`
	Style    string        `json:"style,omitempty"`
	Level    int           `json:"level,omitempty"`
	Text     string        `json:"text,omitempty"`
	Runs     []InlineRun   `json:"runs,omitempty"`
	Ordered  bool          `json:"ordered,omitempty"`
	Items    []ListItem    `json:"items,omitempty"`
	Header   []string      `json:"header,omitempty"`
	Rows     [][]TableCell `json:"rows,omitempty"`
	Widths   []float64     `json:"widths,omitempty"`
	Align    string        `json:"align,omitempty"`
	Path     string        `json:"path,omitempty"`
	WidthCm  float64       `json:"widthCm,omitempty"`
	Caption  string        `json:"caption,omitempty"`
	Chart    *ChartSpec    `json:"chart,omitempty"`
	Language string        `json:"language,omitempty"`
}

// InlineRun 是行内富文本片段。
type InlineRun struct {
	Text      string `json:"text"`
	Bold      bool   `json:"bold,omitempty"`
	Italic    bool   `json:"italic,omitempty"`
	Underline bool   `json:"underline,omitempty"`
	Strike    bool   `json:"strike,omitempty"`
	Code      bool   `json:"code,omitempty"`
	Color     string `json:"color,omitempty"`
	Link      string `json:"link,omitempty"`
}

// ListItem 是列表项；Ordered 仅允许与块级 ordered 一致，避免语义分叉。
type ListItem struct {
	Text    string      `json:"text"`
	Runs    []InlineRun `json:"runs,omitempty"`
	Level   int         `json:"level,omitempty"`
	Ordered *bool       `json:"ordered,omitempty"`
}

// UnmarshalJSON 兼容字符串简写，同时保持对象形态的严格字段校验。
func (i *ListItem) UnmarshalJSON(data []byte) error {
	data = bytes.TrimSpace(data)
	if len(data) > 0 && data[0] == '"' {
		var text string
		if err := json.Unmarshal(data, &text); err != nil {
			return err
		}
		*i = ListItem{Text: text}
		return nil
	}
	type plain ListItem
	var value plain
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&value); err != nil {
		return err
	}
	*i = ListItem(value)
	return nil
}

// TableCell 是表格单元格，支持字符串简写。
type TableCell struct {
	Text  string `json:"text"`
	Align string `json:"align,omitempty"`
	Bold  bool   `json:"bold,omitempty"`
}

// UnmarshalJSON 兼容字符串简写，同时保持对象形态的严格字段校验。
func (c *TableCell) UnmarshalJSON(data []byte) error {
	data = bytes.TrimSpace(data)
	if len(data) > 0 && data[0] == '"' {
		var text string
		if err := json.Unmarshal(data, &text); err != nil {
			return err
		}
		*c = TableCell{Text: text}
		return nil
	}
	type plain TableCell
	var value plain
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&value); err != nil {
		return err
	}
	*c = TableCell(value)
	return nil
}

// ChartSpec 描述内嵌数据图表。
type ChartSpec struct {
	Kind       string        `json:"kind"`
	Title      string        `json:"title,omitempty"`
	Categories []string      `json:"categories"`
	Series     []ChartSeries `json:"series"`
}

// ChartSeries 描述一组图表数据。
type ChartSeries struct {
	Name   string    `json:"name"`
	Values []float64 `json:"values"`
}

// WorkbookIR 是 Excel 工作簿中间表示。
type WorkbookIR struct {
	SchemaVersion int         `json:"schemaVersion"`
	Sheets        []SheetSpec `json:"sheets"`
}

// SheetSpec 描述一个工作表。
type SheetSpec struct {
	Name         string       `json:"name"`
	Columns      []ColumnSpec `json:"columns"`
	Rows         [][]Value    `json:"rows,omitempty"`
	CSVPath      string       `json:"csvPath,omitempty"`
	HasHeader    *bool        `json:"hasHeader,omitempty"`
	StartRow     int          `json:"startRow,omitempty"`
	FreezeHeader *bool        `json:"freezeHeader,omitempty"`
	AutoFilter   *bool        `json:"autoFilter,omitempty"`
}

// ColumnSpec 描述一列的类型、样式与可选公式模板。
type ColumnSpec struct {
	Title   string  `json:"title"`
	Width   float64 `json:"width,omitempty"`
	Format  string  `json:"format,omitempty"`
	Formula string  `json:"formula,omitempty"`
}

// ValueKind 区分 Excel 单元格的显式值类型。
type ValueKind string

const (
	ValueNull    ValueKind = "null"
	ValueString  ValueKind = "string"
	ValueInt     ValueKind = "int"
	ValueFloat   ValueKind = "float"
	ValueBool    ValueKind = "bool"
	ValueFormula ValueKind = "formula"
)

// Value 保留 JSON 数字精度，并区分普通字符串与显式公式。
type Value struct {
	Kind    ValueKind
	Str     string
	Int     int64
	Float   float64
	Bool    bool
	Formula string
}

// UnmarshalJSON 只接受显式 IR 值形态，避免把字符串自动解释为公式。
func (v *Value) UnmarshalJSON(data []byte) error {
	data = bytes.TrimSpace(data)
	if len(data) == 0 {
		return io.ErrUnexpectedEOF
	}
	if bytes.Equal(data, []byte("null")) {
		*v = Value{Kind: ValueNull}
		return nil
	}
	if data[0] == '"' {
		var value string
		if err := json.Unmarshal(data, &value); err != nil {
			return err
		}
		*v = Value{Kind: ValueString, Str: value}
		return nil
	}
	if bytes.Equal(data, []byte("true")) || bytes.Equal(data, []byte("false")) {
		var value bool
		if err := json.Unmarshal(data, &value); err != nil {
			return err
		}
		*v = Value{Kind: ValueBool, Bool: value}
		return nil
	}
	if data[0] == '{' {
		var value struct {
			Formula string `json:"formula"`
		}
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&value); err != nil {
			return err
		}
		if value.Formula == "" {
			return errors.New("公式对象缺少 formula")
		}
		*v = Value{Kind: ValueFormula, Formula: value.Formula}
		return nil
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var number json.Number
	if err := decoder.Decode(&number); err != nil {
		return err
	}
	if integer, err := number.Int64(); err == nil {
		*v = Value{Kind: ValueInt, Int: integer}
		return nil
	}
	floating, err := number.Float64()
	if err != nil {
		return fmt.Errorf("数字无效: %w", err)
	}
	*v = Value{Kind: ValueFloat, Float: floating}
	return nil
}

func (p PageSpec) normalized() PageSpec {
	if p.Size == "" {
		p.Size = "A4"
	}
	if p.Orientation == "" {
		p.Orientation = "portrait"
	}
	if p.MarginsCm.Top == 0 {
		p.MarginsCm.Top = 2.54
	}
	if p.MarginsCm.Bottom == 0 {
		p.MarginsCm.Bottom = 2.54
	}
	if p.MarginsCm.Left == 0 {
		p.MarginsCm.Left = 3.18
	}
	if p.MarginsCm.Right == 0 {
		p.MarginsCm.Right = 3.18
	}
	return p
}

func (s SheetSpec) headerEnabled() bool {
	return s.HasHeader == nil || *s.HasHeader
}

func (s SheetSpec) freezeEnabled() bool {
	return s.FreezeHeader == nil || *s.FreezeHeader
}

func (s SheetSpec) filterEnabled() bool {
	return s.AutoFilter == nil || *s.AutoFilter
}

func (s SheetSpec) firstDataRow() int {
	if s.StartRow == 0 {
		return 2
	}
	return s.StartRow
}
