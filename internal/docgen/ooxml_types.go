package docgen

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strings"
)

const (
	docxNamespace       = "http://schemas.openxmlformats.org/wordprocessingml/2006/main"
	docxRelNamespace    = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"
	docxPackageRelNS    = "http://schemas.openxmlformats.org/package/2006/relationships"
	docxDrawingNS       = "http://schemas.openxmlformats.org/drawingml/2006/wordprocessingDrawing"
	docxPictureNS       = "http://schemas.openxmlformats.org/drawingml/2006/picture"
	docxDrawingMainNS   = "http://schemas.openxmlformats.org/drawingml/2006/main"
	docxContentTypesNS  = "http://schemas.openxmlformats.org/package/2006/content-types"
	docxCoreNS          = "http://schemas.openxmlformats.org/package/2006/metadata/core-properties"
	docxDublinCoreNS    = "http://purl.org/dc/elements/1.1/"
	docxDublinTermsNS   = "http://purl.org/dc/terms/"
	docxExtendedPropNS  = "http://schemas.openxmlformats.org/officeDocument/2006/extended-properties"
	docxOfficeRelPrefix = docxRelNamespace + "/"
)

// 以下结构体按 ECMA-376 的 CT_* 子元素顺序声明字段；不能为拼接方便调整字段顺序。
type docxXMLName struct {
	XMLName xml.Name
}

type docxText struct {
	Space string `xml:"http://www.w3.org/XML/1998/namespace space,attr,omitempty"`
	Text  string `xml:",chardata"`
}

type docxRunProperties struct {
	RunStyle  string         `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main rStyle,omitempty"`
	Fonts     *docxFonts     `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main rFonts,omitempty"`
	Bold      *docxToggle    `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main b,omitempty"`
	BoldCS    *docxToggle    `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main bCs,omitempty"`
	Italic    *docxToggle    `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main i,omitempty"`
	ItalicCS  *docxToggle    `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main iCs,omitempty"`
	Strike    *docxToggle    `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main strike,omitempty"`
	Color     *docxColor     `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main color,omitempty"`
	Size      *docxValue     `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main sz,omitempty"`
	SizeCS    *docxValue     `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main szCs,omitempty"`
	Highlight *docxHighlight `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main highlight,omitempty"`
	Underline *docxUnderline `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main u,omitempty"`
	Border    *docxRunBorder `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main bdr,omitempty"`
	Shading   *docxShading   `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main shd,omitempty"`
}

type docxToggle struct {
	Value string `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main val,attr,omitempty"`
}

type docxFonts struct {
	ASCII      string `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main ascii,attr,omitempty"`
	HAnsi      string `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main hAnsi,attr,omitempty"`
	EastAsia   string `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main eastAsia,attr,omitempty"`
	CS         string `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main cs,attr,omitempty"`
	ASCIITheme string `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main asciiTheme,attr,omitempty"`
	HAnsiTheme string `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main hAnsiTheme,attr,omitempty"`
}

type docxColor struct {
	Value string `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main val,attr"`
}

type docxHighlight struct {
	Value string `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main val,attr"`
}

type docxUnderline struct {
	Value string `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main val,attr"`
}

type docxRunBorder struct {
	Value string `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main val,attr"`
	Size  string `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main sz,attr"`
	Space string `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main space,attr"`
	Color string `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main color,attr"`
}

type docxShading struct {
	Value     string `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main val,attr,omitempty"`
	Color     string `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main color,attr,omitempty"`
	Fill      string `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main fill,attr,omitempty"`
	ThemeFill string `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main themeFill,attr,omitempty"`
}

type docxBreak struct {
	Type string `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main type,attr,omitempty"`
}

type docxFieldChar struct {
	Type string `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main fldCharType,attr"`
}

type docxInstrText struct {
	Space string `xml:"http://www.w3.org/XML/1998/namespace space,attr,omitempty"`
	Text  string `xml:",chardata"`
}

type docxRun struct {
	Properties *docxRunProperties `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main rPr,omitempty"`
	Text       *docxText          `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main t,omitempty"`
	Break      *docxBreak         `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main br,omitempty"`
	FieldChar  *docxFieldChar     `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main fldChar,omitempty"`
	InstrText  *docxInstrText     `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main instrText,omitempty"`
	Tab        *struct{}          `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main tab,omitempty"`
}

type docxHyperlink struct {
	ID     string    `xml:"http://schemas.openxmlformats.org/officeDocument/2006/relationships id,attr,omitempty"`
	Anchor string    `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main anchor,attr,omitempty"`
	Runs   []docxRun `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main r"`
}

type docxParagraphStyle struct {
	Value string `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main val,attr"`
}

type docxNumberingLevel struct {
	Level int `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main ilvl,attr"`
}

type docxNumberingID struct {
	Value int `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main val,attr"`
}

type docxNumberingProperties struct {
	Level *docxNumberingLevel `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main ilvl,omitempty"`
	ID    *docxNumberingID    `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main numId,omitempty"`
}

type docxParagraphBorder struct {
	Value string `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main val,attr"`
	Size  string `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main sz,attr"`
	Space string `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main space,attr"`
	Color string `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main color,attr"`
}

type docxParagraphBorders struct {
	Left *docxParagraphBorder `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main left,omitempty"`
}

type docxParagraphProperties struct {
	Style          *docxParagraphStyle      `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main pStyle,omitempty"`
	KeepNext       *docxToggle              `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main keepNext,omitempty"`
	KeepLines      *docxToggle              `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main keepLines,omitempty"`
	PageBreak      *docxToggle              `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main pageBreakBefore,omitempty"`
	Numbering      *docxNumberingProperties `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main numPr,omitempty"`
	Borders        *docxParagraphBorders    `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main pBdr,omitempty"`
	Shading        *docxShading             `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main shd,omitempty"`
	Spacing        *docxSpacing             `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main spacing,omitempty"`
	Indent         *docxIndent              `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main ind,omitempty"`
	ContextSpacing *docxToggle              `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main contextualSpacing,omitempty"`
	Justification  *docxJustification       `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main jc,omitempty"`
	OutlineLevel   *int                     `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main outlineLvl,omitempty"`
}

type docxJustification struct {
	Value string `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main val,attr"`
}

type docxSpacing struct {
	Before int    `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main before,attr,omitempty"`
	After  int    `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main after,attr,omitempty"`
	Line   int    `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main line,attr,omitempty"`
	Rule   string `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main lineRule,attr,omitempty"`
}

type docxIndent struct {
	Left      int `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main left,attr,omitempty"`
	Right     int `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main right,attr,omitempty"`
	FirstLine int `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main firstLine,attr,omitempty"`
	Hanging   int `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main hanging,attr,omitempty"`
}

type docxInline struct {
	Run       *docxRun
	Hyperlink *docxHyperlink
	Drawing   *docxDrawingParagraphContent
}

type docxParagraph struct {
	Properties *docxParagraphProperties `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main pPr,omitempty"`
	Inlines    []docxInline
}

// MarshalXML 保留 pPr 在前、多个 run/超链接按 IR 顺序在后的契约。
func (p docxParagraph) MarshalXML(encoder *xml.Encoder, start xml.StartElement) error {
	start.Name = docxNamespaceStart("p").Name
	if err := encoder.EncodeToken(start); err != nil {
		return err
	}
	if p.Properties != nil {
		if err := encoder.EncodeElement(p.Properties, docxStart("pPr")); err != nil {
			return err
		}
	}
	for _, inline := range p.Inlines {
		if inline.Run != nil {
			if err := encoder.EncodeElement(inline.Run, docxStart("r")); err != nil {
				return err
			}
		} else if inline.Hyperlink != nil {
			if err := encoder.EncodeElement(inline.Hyperlink, docxStart("hyperlink")); err != nil {
				return err
			}
		} else if inline.Drawing != nil {
			if err := encoder.EncodeElement(inline.Drawing, docxStart("r")); err != nil {
				return err
			}
		}
	}
	return encoder.EncodeToken(start.End())
}

type docxBodyItem struct {
	Paragraph *docxParagraph
	Table     *docxTable
}

type docxBody struct {
	Items   []docxBodyItem
	Section *docxSectionProperties
}

// MarshalXML 保证正文块相对顺序不变，且 sectPr 始终位于 body 末尾。
func (b docxBody) MarshalXML(encoder *xml.Encoder, start xml.StartElement) error {
	start.Name.Local = "body"
	if err := encoder.EncodeToken(start); err != nil {
		return err
	}
	for _, item := range b.Items {
		switch {
		case item.Paragraph != nil:
			if err := encoder.EncodeElement(item.Paragraph, docxStart("p")); err != nil {
				return err
			}
		case item.Table != nil:
			if err := encoder.EncodeElement(item.Table, docxStart("tbl")); err != nil {
				return err
			}
		}
	}
	if b.Section != nil {
		if err := encoder.EncodeElement(b.Section, docxStart("sectPr")); err != nil {
			return err
		}
	}
	return encoder.EncodeToken(start.End())
}

type docxDocument struct {
	XMLName xml.Name `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main document"`
	Body    docxBody `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main body"`
}

type docxTableWidth struct {
	Type string `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main type,attr"`
	W    int    `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main w,attr"`
}

type docxTableBorders struct {
	Top     *docxTableBorder `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main top,omitempty"`
	Left    *docxTableBorder `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main left,omitempty"`
	Bottom  *docxTableBorder `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main bottom,omitempty"`
	Right   *docxTableBorder `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main right,omitempty"`
	InsideH *docxTableBorder `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main insideH,omitempty"`
	InsideV *docxTableBorder `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main insideV,omitempty"`
}

type docxTableBorder struct {
	Value string `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main val,attr"`
	Size  string `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main sz,attr"`
	Color string `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main color,attr"`
}

type docxCellMargin struct {
	Type string `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main type,attr"`
	W    int    `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main w,attr"`
}

type docxCellMargins struct {
	Top    *docxCellMargin `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main top,omitempty"`
	Left   *docxCellMargin `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main left,omitempty"`
	Bottom *docxCellMargin `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main bottom,omitempty"`
	Right  *docxCellMargin `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main right,omitempty"`
}

type docxTableLook struct {
	Value       string `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main val,attr"`
	FirstRow    string `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main firstRow,attr"`
	LastRow     string `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main lastRow,attr"`
	FirstColumn string `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main firstColumn,attr"`
	LastColumn  string `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main lastColumn,attr"`
	NoHBand     string `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main noHBand,attr"`
	NoVBand     string `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main noVBand,attr"`
}

type docxTableProperties struct {
	Style   *docxParagraphStyle `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main tblStyle,omitempty"`
	Width   *docxTableWidth     `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main tblW,omitempty"`
	Borders *docxTableBorders   `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main tblBorders,omitempty"`
	Margins *docxCellMargins    `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main tblCellMar,omitempty"`
	Look    *docxTableLook      `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main tblLook,omitempty"`
}

type docxGridColumn struct {
	W int `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main w,attr"`
}

type docxTableRowProperties struct {
	Header    *docxToggle `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main tblHeader,omitempty"`
	CantSplit *docxToggle `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main cantSplit,omitempty"`
}

type docxCellProperties struct {
	Width         *docxTableWidth `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main tcW,omitempty"`
	Shading       *docxShading    `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main shd,omitempty"`
	VerticalAlign *docxValue      `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main vAlign,omitempty"`
}

type docxTableCell struct {
	Properties *docxCellProperties `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main tcPr,omitempty"`
	Paragraphs []docxParagraph
}

func (c docxTableCell) MarshalXML(encoder *xml.Encoder, start xml.StartElement) error {
	start.Name = docxNamespaceStart("tc").Name
	if err := encoder.EncodeToken(start); err != nil {
		return err
	}
	if c.Properties != nil {
		if err := encoder.EncodeElement(c.Properties, docxStart("tcPr")); err != nil {
			return err
		}
	}
	for _, paragraph := range c.Paragraphs {
		if err := encoder.EncodeElement(paragraph, docxStart("p")); err != nil {
			return err
		}
	}
	return encoder.EncodeToken(start.End())
}

type docxTableRow struct {
	Properties *docxTableRowProperties `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main trPr,omitempty"`
	Cells      []docxTableCell
}

func (r docxTableRow) MarshalXML(encoder *xml.Encoder, start xml.StartElement) error {
	start.Name = docxNamespaceStart("tr").Name
	if err := encoder.EncodeToken(start); err != nil {
		return err
	}
	if r.Properties != nil {
		if err := encoder.EncodeElement(r.Properties, docxStart("trPr")); err != nil {
			return err
		}
	}
	for _, cell := range r.Cells {
		if err := encoder.EncodeElement(cell, docxStart("tc")); err != nil {
			return err
		}
	}
	return encoder.EncodeToken(start.End())
}

type docxTableGrid struct {
	Columns []docxGridColumn `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main gridCol"`
}

type docxTable struct {
	XMLName    xml.Name             `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main tbl"`
	Properties *docxTableProperties `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main tblPr,omitempty"`
	Grid       *docxTableGrid       `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main tblGrid,omitempty"`
	Rows       []docxTableRow       `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main tr"`
}

type docxHeaderReference struct {
	Type string `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main type,attr"`
	ID   string `xml:"http://schemas.openxmlformats.org/officeDocument/2006/relationships id,attr"`
}

type docxPageSize struct {
	Width       int    `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main w,attr"`
	Height      int    `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main h,attr"`
	Orientation string `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main orient,attr,omitempty"`
}

type docxPageMargins struct {
	Top    int `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main top,attr"`
	Right  int `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main right,attr"`
	Bottom int `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main bottom,attr"`
	Left   int `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main left,attr"`
	Header int `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main header,attr,omitempty"`
	Footer int `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main footer,attr,omitempty"`
	Gutter int `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main gutter,attr,omitempty"`
}

type docxColumns struct {
	Space int `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main space,attr"`
}

type docxDocumentGrid struct {
	LinePitch int `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main linePitch,attr"`
}

type docxSectionProperties struct {
	XMLName  xml.Name              `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main sectPr"`
	Headers  []docxHeaderReference `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main headerReference,omitempty"`
	Footers  []docxHeaderReference `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main footerReference,omitempty"`
	PageSize *docxPageSize         `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main pgSz,omitempty"`
	Margins  *docxPageMargins      `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main pgMar,omitempty"`
	Columns  *docxColumns          `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main cols,omitempty"`
	Grid     *docxDocumentGrid     `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main docGrid,omitempty"`
}

type docxHeaderFooter struct {
	XMLName    xml.Name
	Paragraphs []docxParagraph
}

func (h docxHeaderFooter) MarshalXML(encoder *xml.Encoder, start xml.StartElement) error {
	if h.XMLName.Local != "" {
		start.Name = h.XMLName
	}
	if err := encoder.EncodeToken(start); err != nil {
		return err
	}
	for _, paragraph := range h.Paragraphs {
		if err := encoder.EncodeElement(paragraph, docxStart("p")); err != nil {
			return err
		}
	}
	return encoder.EncodeToken(start.End())
}

type docxRelationship struct {
	ID     string `xml:"Id,attr"`
	Type   string `xml:"Type,attr"`
	Target string `xml:"Target,attr"`
	Mode   string `xml:"TargetMode,attr,omitempty"`
}

type docxRelationships struct {
	XMLName       xml.Name           `xml:"http://schemas.openxmlformats.org/package/2006/relationships Relationships"`
	Relationships []docxRelationship `xml:"Relationship"`
}

type docxContentTypeDefault struct {
	Extension   string `xml:"Extension,attr"`
	ContentType string `xml:"ContentType,attr"`
}

type docxContentTypeOverride struct {
	PartName    string `xml:"PartName,attr"`
	ContentType string `xml:"ContentType,attr"`
}

type docxContentTypes struct {
	XMLName   xml.Name                  `xml:"http://schemas.openxmlformats.org/package/2006/content-types Types"`
	Defaults  []docxContentTypeDefault  `xml:"Default"`
	Overrides []docxContentTypeOverride `xml:"Override"`
}

type docxCoreProperties struct {
	XMLName      xml.Name `xml:"http://schemas.openxmlformats.org/package/2006/metadata/core-properties coreProperties"`
	Title        string   `xml:"http://purl.org/dc/elements/1.1/ title,omitempty"`
	Subject      string   `xml:"http://purl.org/dc/elements/1.1/ subject,omitempty"`
	Creator      string   `xml:"http://purl.org/dc/elements/1.1/ creator,omitempty"`
	Keywords     string   `xml:"http://purl.org/dc/elements/1.1/ keywords,omitempty"`
	LastModified string   `xml:"http://schemas.openxmlformats.org/package/2006/metadata/core-properties lastModifiedBy,omitempty"`
	Revision     string   `xml:"http://schemas.openxmlformats.org/package/2006/metadata/core-properties revision,omitempty"`
	Created      string   `xml:"http://purl.org/dc/terms/ created,omitempty"`
	Modified     string   `xml:"http://purl.org/dc/terms/ modified,omitempty"`
}

type docxExtendedProperties struct {
	XMLName     xml.Name `xml:"http://schemas.openxmlformats.org/officeDocument/2006/extended-properties Properties"`
	Application string   `xml:"Application"`
}

type docxSettings struct {
	XMLName        xml.Name   `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main settings"`
	Zoom           *docxZoom  `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main zoom,omitempty"`
	DefaultTabStop *docxValue `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main defaultTabStop,omitempty"`
	UpdateFields   *docxValue `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main updateFields,omitempty"`
}

type docxZoom struct {
	Percent string `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main percent,attr"`
}

type docxValue struct {
	Value string `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main val,attr"`
}

type docxStyle struct {
	XMLName   xml.Name                 `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main style"`
	Type      string                   `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main type,attr"`
	ID        string                   `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main styleId,attr"`
	Default   string                   `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main default,attr,omitempty"`
	Name      string                   `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main name,attr,omitempty"`
	BasedOn   string                   `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main basedOn,attr,omitempty"`
	Next      string                   `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main next,attr,omitempty"`
	QFormat   *docxToggle              `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main qFormat,omitempty"`
	Paragraph *docxParagraphProperties `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main pPr,omitempty"`
	Run       *docxRunProperties       `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main rPr,omitempty"`
	Table     *docxTableProperties     `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main tblPr,omitempty"`
}

type docxRunDefaults struct {
	Run *docxRunProperties `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main rPr"`
}

type docxParagraphDefaults struct {
	Paragraph *docxParagraphProperties `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main pPr"`
}

type docxDocumentDefaults struct {
	Run       *docxRunDefaults       `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main rPrDefault"`
	Paragraph *docxParagraphDefaults `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main pPrDefault"`
}

type docxStyles struct {
	XMLName  xml.Name              `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main styles"`
	Defaults *docxDocumentDefaults `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main docDefaults,omitempty"`
	Styles   []docxStyle           `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main style"`
}

type docxNumberingLevelDefinition struct {
	Start     int                      `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main start,attr"`
	Format    string                   `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main numFmt,attr"`
	Text      string                   `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main lvlText,attr"`
	Justify   string                   `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main lvlJc,attr"`
	Paragraph *docxParagraphProperties `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main pPr,omitempty"`
	Run       *docxRunProperties       `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main rPr,omitempty"`
}

type docxAbstractNumbering struct {
	XMLName    xml.Name                       `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main abstractNum"`
	ID         int                            `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main abstractNumId,attr"`
	MultiLevel string                         `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main multiLevelType,attr,omitempty"`
	Levels     []docxNumberingLevelDefinition `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main lvl"`
}

type docxNumberingInstance struct {
	XMLName    xml.Name   `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main num"`
	ID         int        `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main numId,attr"`
	AbstractID *docxValue `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main abstractNumId"`
}

type docxNumbering struct {
	XMLName   xml.Name                `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main numbering"`
	Abstracts []docxAbstractNumbering `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main abstractNum"`
	Instances []docxNumberingInstance `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main num"`
}

type docxFont struct {
	Name string `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main name,attr"`
}

type docxFontTable struct {
	XMLName xml.Name   `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main fonts"`
	Fonts   []docxFont `xml:"http://schemas.openxmlformats.org/wordprocessingml/2006/main font"`
}

type docxInlineDrawing struct {
	ID    string `xml:"http://schemas.openxmlformats.org/officeDocument/2006/relationships embed,attr"`
	CX    int    `xml:"-"` // 尺寸由下方绘图结构承载，避免生成两套事实来源。
	CY    int    `xml:"-"`
	DocID int    `xml:"-"`
	Name  string `xml:"-"`
	Descr string `xml:"-"`
}

type docxExtent struct {
	CX int `xml:"cx,attr"`
	CY int `xml:"cy,attr"`
}

type docxEffectExtent struct {
	Left   int `xml:"l,attr"`
	Top    int `xml:"t,attr"`
	Right  int `xml:"r,attr"`
	Bottom int `xml:"b,attr"`
}

type docxDrawingProperties struct {
	ID    int    `xml:"id,attr"`
	Name  string `xml:"name,attr"`
	Descr string `xml:"descr,attr,omitempty"`
}

type docxGraphicFrameLocks struct {
	NoChangeAspect string `xml:"noChangeAspect,attr"`
}

type docxGraphicFrameProperties struct {
	Locks *docxGraphicFrameLocks `xml:"http://schemas.openxmlformats.org/drawingml/2006/main graphicFrameLocks,omitempty"`
}

type docxGraphic struct {
	Data *docxGraphicData `xml:"http://schemas.openxmlformats.org/drawingml/2006/main graphicData"`
}

type docxGraphicData struct {
	URI string       `xml:"uri,attr"`
	Pic *docxPicture `xml:"http://schemas.openxmlformats.org/drawingml/2006/picture pic,omitempty"`
}

type docxPictureNonVisual struct {
	Properties *docxDrawingProperties `xml:"http://schemas.openxmlformats.org/drawingml/2006/picture cNvPr"`
	Picture    *struct{}              `xml:"http://schemas.openxmlformats.org/drawingml/2006/picture cNvPicPr"`
}

type docxPicture struct {
	NonVisual *docxPictureNonVisual `xml:"http://schemas.openxmlformats.org/drawingml/2006/picture nvPicPr"`
	BlipFill  *docxBlipFill         `xml:"http://schemas.openxmlformats.org/drawingml/2006/picture blipFill"`
	Shape     *docxPictureShape     `xml:"http://schemas.openxmlformats.org/drawingml/2006/picture spPr"`
}

type docxBlip struct {
	Embed string `xml:"http://schemas.openxmlformats.org/officeDocument/2006/relationships embed,attr"`
}

type docxStretch struct {
	Fill *docxFillRectangle `xml:"http://schemas.openxmlformats.org/drawingml/2006/main fillRect"`
}

type docxBlipFill struct {
	Blip    *docxBlip    `xml:"http://schemas.openxmlformats.org/drawingml/2006/main blip"`
	Stretch *docxStretch `xml:"http://schemas.openxmlformats.org/drawingml/2006/main stretch"`
}

type docxTransform struct {
	Offset *docxOffset `xml:"http://schemas.openxmlformats.org/drawingml/2006/main off"`
	Extent *docxExtent `xml:"http://schemas.openxmlformats.org/drawingml/2006/main ext"`
}

type docxOffset struct {
	X int `xml:"x,attr"`
	Y int `xml:"y,attr"`
}

type docxPresetGeometry struct {
	Preset string `xml:"prst,attr"`
}

type docxPictureShape struct {
	Transform *docxTransform      `xml:"http://schemas.openxmlformats.org/drawingml/2006/main xfrm"`
	Geometry  *docxPresetGeometry `xml:"http://schemas.openxmlformats.org/drawingml/2006/main prstGeom"`
}

type docxFillRectangle struct{}

type docxWordDrawing struct {
	Inline *docxInlineDrawingContainer `xml:"http://schemas.openxmlformats.org/drawingml/2006/wordprocessingDrawing inline"`
}

type docxInlineDrawingContainer struct {
	Extent     *docxExtent                 `xml:"http://schemas.openxmlformats.org/drawingml/2006/wordprocessingDrawing extent"`
	Effect     *docxEffectExtent           `xml:"http://schemas.openxmlformats.org/drawingml/2006/wordprocessingDrawing effectExtent,omitempty"`
	Properties *docxDrawingProperties      `xml:"http://schemas.openxmlformats.org/drawingml/2006/wordprocessingDrawing docPr"`
	Frame      *docxGraphicFrameProperties `xml:"http://schemas.openxmlformats.org/drawingml/2006/wordprocessingDrawing cNvGraphicFramePr,omitempty"`
	Graphic    *docxGraphic                `xml:"http://schemas.openxmlformats.org/drawingml/2006/main graphic"`
}

// paragraphContent 是 run 的受控扩展；这里只允许绘图，防止任意模型文本成为 XML。
type docxDrawingParagraphContent struct {
	Drawing *docxWordDrawing
}

func (d docxDrawingParagraphContent) MarshalXML(encoder *xml.Encoder, start xml.StartElement) error {
	start.Name = docxNamespaceStart("r").Name
	if err := encoder.EncodeToken(start); err != nil {
		return err
	}
	if d.Drawing != nil {
		if err := encoder.EncodeElement(d.Drawing, docxStart("drawing")); err != nil {
			return err
		}
	}
	return encoder.EncodeToken(start.End())
}

// marshalOOXML 统一为 XML 声明 + 规范化换行；模板改写另行走 token 流。
func marshalOOXML(value any) ([]byte, error) {
	data, err := xml.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("编码 OOXML: %w", err)
	}
	return canonicalizeOOXML(data)
}

// canonicalizeOOXML 把 encoding/xml 的 URI 名称稳定为 OOXML 常用前缀，并在根节点补齐声明。
func canonicalizeOOXML(data []byte) ([]byte, error) {
	prefixes := map[string]string{
		docxNamespace: "w", docxRelNamespace: "r", docxDrawingNS: "wp", docxDrawingMainNS: "a", docxPictureNS: "pic",
		docxCoreNS: "cp", docxDublinCoreNS: "dc", docxDublinTermsNS: "dcterms",
		docxPackageRelNS: "", docxContentTypesNS: "", docxExtendedPropNS: "",
		"http://www.w3.org/XML/1998/namespace": "xml",
	}
	decoder := xml.NewDecoder(bytes.NewReader(data))
	decoder.Strict = true
	var root *xmlNode
	var stack []*xmlNode
	used := make(map[string]struct{})
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("检查 OOXML 命名空间: %w", err)
		}
		switch value := token.(type) {
		case xml.StartElement:
			prefix, exists := prefixes[value.Name.Space]
			if value.Name.Space != "" && !exists {
				return nil, fmt.Errorf("不支持的 OOXML 命名空间 %q", value.Name.Space)
			}
			local := value.Name.Local
			if prefix != "" {
				local = prefix + ":" + local
				used[prefix] = struct{}{}
			} else if value.Name.Space != "" {
				used[""] = struct{}{}
			}
			node := &xmlNode{Name: xml.Name{Local: local}}
			for _, attr := range value.Attr {
				if attr.Name.Space == "xmlns" || attr.Name.Local == "xmlns" || strings.HasPrefix(attr.Name.Local, "xmlns:") {
					continue
				}
				attrPrefix, attrExists := prefixes[attr.Name.Space]
				if attr.Name.Space != "" && !attrExists {
					return nil, fmt.Errorf("不支持的 OOXML 属性命名空间 %q", attr.Name.Space)
				}
				attrLocal := attr.Name.Local
				if attrPrefix != "" {
					attrLocal = attrPrefix + ":" + attrLocal
					if attrPrefix != "xml" {
						used[attrPrefix] = struct{}{}
					}
				}
				node.Attrs = append(node.Attrs, xml.Attr{Name: xml.Name{Local: attrLocal}, Value: attr.Value})
			}
			if len(stack) == 0 {
				if root != nil {
					return nil, errors.New("OOXML 包含多个根元素")
				}
				root = node
			} else {
				parent := stack[len(stack)-1]
				parent.Children = append(parent.Children, node)
			}
			stack = append(stack, node)
		case xml.EndElement:
			if len(stack) == 0 {
				return nil, errors.New("OOXML 结束元素多余")
			}
			stack = stack[:len(stack)-1]
		case xml.CharData:
			if len(stack) > 0 {
				stack[len(stack)-1].Text += string(value)
			}
		}
	}
	if root == nil || len(stack) != 0 {
		return nil, errors.New("OOXML 根元素缺失或未闭合")
	}
	for _, namespace := range []struct{ prefix, uri string }{
		{"w", docxNamespace}, {"r", docxRelNamespace}, {"wp", docxDrawingNS}, {"a", docxDrawingMainNS}, {"pic", docxPictureNS},
		{"cp", docxCoreNS}, {"dc", docxDublinCoreNS}, {"dcterms", docxDublinTermsNS},
	} {
		if _, exists := used[namespace.prefix]; exists {
			root.Attrs = append(root.Attrs, xml.Attr{Name: xml.Name{Local: "xmlns:" + namespace.prefix}, Value: namespace.uri})
		}
	}
	if _, exists := used[""]; exists {
		for _, namespace := range []struct{ uri string }{{docxPackageRelNS}, {docxContentTypesNS}, {docxExtendedPropNS}} {
			if root.Name.Space == "" && bytes.Contains(data, []byte(`xmlns="`+namespace.uri+`"`)) {
				root.Attrs = append(root.Attrs, xml.Attr{Name: xml.Name{Local: "xmlns"}, Value: namespace.uri})
				break
			}
		}
	}
	return encodeXMLNode(root)
}

func docxStart(local string) xml.StartElement {
	return docxNamespaceStart(local)
}

func docxNamespaceStart(local string) xml.StartElement {
	return xml.StartElement{Name: xml.Name{Space: docxNamespace, Local: local}}
}

func docxToggleOn() *docxToggle { return &docxToggle{Value: "1"} }

func docxAttribute(name, value string) xml.Attr {
	return xml.Attr{Name: xml.Name{Local: name}, Value: value}
}

func docxParagraphPlain(text string) docxParagraph {
	return docxParagraph{Inlines: []docxInline{{Run: &docxRun{Text: newDocxText(text)}}}}
}

func newDocxText(text string) *docxText {
	space := ""
	if text != strings.TrimSpace(text) {
		space = "preserve"
	}
	return &docxText{Space: space, Text: sanitizeXMLText(text)}
}

// xmlNode 只用于用户模板的 token 流改写，保留原始前缀与属性顺序。
type xmlNode struct {
	Name     xml.Name
	Attrs    []xml.Attr
	Text     string
	Children []*xmlNode
}

func rawXMLName(name xml.Name) xml.Name {
	if name.Space == "" || strings.Contains(name.Space, "/") {
		return name
	}
	if name.Space == "xmlns" {
		return xml.Name{Local: "xmlns:" + name.Local}
	}
	return xml.Name{Local: name.Space + ":" + name.Local}
}

func (n *xmlNode) rawLocal() string {
	if index := strings.LastIndexByte(n.Name.Local, ':'); index >= 0 {
		return n.Name.Local[index+1:]
	}
	return n.Name.Local
}

func (n *xmlNode) is(name string) bool {
	return n != nil && n.rawLocal() == name
}

func (n *xmlNode) attribute(local string) string {
	if n == nil {
		return ""
	}
	for _, attr := range n.Attrs {
		name := attr.Name.Local
		if index := strings.LastIndexByte(name, ':'); index >= 0 {
			name = name[index+1:]
		}
		if name == local {
			return attr.Value
		}
	}
	return ""
}

func (n *xmlNode) direct(name string) *xmlNode {
	if n == nil {
		return nil
	}
	for _, child := range n.Children {
		if child.is(name) {
			return child
		}
	}
	return nil
}

func (n *xmlNode) descendants(name string) []*xmlNode {
	var result []*xmlNode
	if n == nil {
		return result
	}
	for _, child := range n.Children {
		if child.is(name) {
			result = append(result, child)
		}
		result = append(result, child.descendants(name)...)
	}
	return result
}

func (n *xmlNode) textContent() string {
	if n == nil {
		return ""
	}
	var builder strings.Builder
	builder.WriteString(n.Text)
	for _, child := range n.Children {
		builder.WriteString(child.textContent())
	}
	return builder.String()
}

func (n *xmlNode) paragraphText() string {
	var builder strings.Builder
	if n == nil {
		return ""
	}
	for _, text := range n.descendants("t") {
		builder.WriteString(text.textContent())
	}
	return builder.String()
}

func parseXMLNode(data []byte) (*xmlNode, error) {
	decoder := xml.NewDecoder(bytes.NewReader(data))
	decoder.Strict = true
	var root *xmlNode
	var stack []*xmlNode
	for {
		token, err := decoder.RawToken()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch value := token.(type) {
		case xml.StartElement:
			node := &xmlNode{Name: rawXMLName(value.Name), Attrs: make([]xml.Attr, 0, len(value.Attr))}
			for _, attr := range value.Attr {
				attr.Name = rawXMLName(attr.Name)
				node.Attrs = append(node.Attrs, attr)
			}
			if len(stack) == 0 {
				if root != nil {
					return nil, errors.New("XML 包含多个根元素")
				}
				root = node
			} else {
				parent := stack[len(stack)-1]
				parent.Children = append(parent.Children, node)
			}
			stack = append(stack, node)
		case xml.EndElement:
			if len(stack) == 0 {
				return nil, errors.New("XML 结束元素多余")
			}
			stack = stack[:len(stack)-1]
		case xml.CharData:
			if len(stack) > 0 {
				stack[len(stack)-1].Text += string(value)
			} else if strings.TrimSpace(string(value)) != "" {
				return nil, errors.New("XML 根元素外存在文本")
			}
		}
	}
	if root == nil || len(stack) != 0 {
		return nil, errors.New("XML 根元素缺失或未闭合")
	}
	return root, nil
}

func encodeXMLNode(root *xmlNode) ([]byte, error) {
	if root == nil {
		return nil, errors.New("XML 根元素为空")
	}
	var buffer bytes.Buffer
	encoder := xml.NewEncoder(&buffer)
	var encode func(*xmlNode) error
	encode = func(node *xmlNode) error {
		if err := encoder.EncodeToken(xml.StartElement{Name: node.Name, Attr: node.Attrs}); err != nil {
			return err
		}
		if node.Text != "" {
			if err := encoder.EncodeToken(xml.CharData(node.Text)); err != nil {
				return err
			}
		}
		for _, child := range node.Children {
			if err := encode(child); err != nil {
				return err
			}
		}
		return encoder.EncodeToken(xml.EndElement{Name: node.Name})
	}
	if err := encode(root); err != nil {
		return nil, err
	}
	if err := encoder.Flush(); err != nil {
		return nil, err
	}
	return append([]byte(xml.Header), buffer.Bytes()...), nil
}

func appendXMLChild(parent *xmlNode, child *xmlNode) {
	if parent != nil && child != nil {
		parent.Children = append(parent.Children, child)
	}
}

func insertXMLChildrenBefore(parent *xmlNode, before string, children ...*xmlNode) {
	if parent == nil || len(children) == 0 {
		return
	}
	index := len(parent.Children)
	for i, child := range parent.Children {
		if child.is(before) {
			index = i
			break
		}
	}
	result := make([]*xmlNode, 0, len(parent.Children)+len(children))
	result = append(result, parent.Children[:index]...)
	result = append(result, children...)
	result = append(result, parent.Children[index:]...)
	parent.Children = result
}
