package docgen

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
)

const (
	maxPPTXEntries             = 2000
	maxPPTXUncompressedBytes   = MaxOutputBytes
	pptxContentTypesNamespace  = "http://schemas.openxmlformats.org/package/2006/content-types"
	pptxRelationshipsNamespace = "http://schemas.openxmlformats.org/package/2006/relationships"
	pptxOfficeNamespace        = "http://schemas.openxmlformats.org/officeDocument/2006"
	pptxOfficeRelationships    = pptxOfficeNamespace + "/relationships"
	pptxPresentationNamespace  = "http://schemas.openxmlformats.org/presentationml/2006/main"
	pptxDrawingNamespace       = "http://schemas.openxmlformats.org/drawingml/2006/main"
)

var pptxSlidePartPattern = regexp.MustCompile(`^ppt/slides/slide([1-9][0-9]*)\.xml$`)

type pptxContentTypes struct {
	XMLName   xml.Name              `xml:"http://schemas.openxmlformats.org/package/2006/content-types Types"`
	Defaults  []pptxContentDefault  `xml:"Default"`
	Overrides []pptxContentOverride `xml:"Override"`
}

type pptxContentDefault struct {
	Extension   string `xml:"Extension,attr"`
	ContentType string `xml:"ContentType,attr"`
}

type pptxContentOverride struct {
	PartName    string `xml:"PartName,attr"`
	ContentType string `xml:"ContentType,attr"`
}

type pptxRelationships struct {
	XMLName       xml.Name              `xml:"http://schemas.openxmlformats.org/package/2006/relationships Relationships"`
	Relationships []pptxRelationshipXML `xml:"Relationship"`
}

type pptxRelationshipXML struct {
	ID         string `xml:"Id,attr"`
	Type       string `xml:"Type,attr"`
	Target     string `xml:"Target,attr"`
	TargetMode string `xml:"TargetMode,attr"`
}

type pptxPresentation struct {
	XMLName xml.Name  `xml:"http://schemas.openxmlformats.org/presentationml/2006/main presentation"`
	Masters []pptxRef `xml:"http://schemas.openxmlformats.org/presentationml/2006/main sldMasterIdLst>sldMasterId"`
	Slides  []pptxRef `xml:"http://schemas.openxmlformats.org/presentationml/2006/main sldIdLst>sldId"`
}

type pptxRef struct {
	ID  uint32
	RID string
}

func (r *pptxRef) UnmarshalXML(decoder *xml.Decoder, start xml.StartElement) error {
	*r = pptxRef{}
	for _, attribute := range start.Attr {
		switch {
		case attribute.Name.Space == "" && attribute.Name.Local == "id":
			id, err := strconv.ParseUint(attribute.Value, 10, 32)
			if err != nil {
				return err
			}
			r.ID = uint32(id)
		case attribute.Name.Space == pptxOfficeRelationships && attribute.Name.Local == "id":
			r.RID = attribute.Value
		}
	}
	return decoder.Skip()
}

// inspectPPTX 在产物离开临时目录前验证 OOXML 包、页数与主动内容边界。
func inspectPPTX(data []byte, expectedSlides int) error {
	return inspectPPTXContext(context.Background(), data, expectedSlides)
}

func inspectPPTXContext(ctx Context, data []byte, expectedSlides int) error {
	if expectedSlides < 1 || expectedSlides > maxDeckSlides {
		return errors.New("PPTX 预期页数必须在 1–100 之间")
	}
	packageReader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return fmt.Errorf("重新打开 PPTX: %w", err)
	}
	if len(packageReader.File) > maxPPTXEntries {
		return fmt.Errorf("PPTX 部件数量超过 %d", maxPPTXEntries)
	}
	seen := make(map[string]struct{}, len(packageReader.File))
	parts := make(map[string][]byte, len(packageReader.File))
	var uncompressedTotal uint64
	for _, file := range packageReader.File {
		if err := checkContext(ctx); err != nil {
			return err
		}
		name := file.Name
		isDirectory := strings.HasSuffix(name, "/")
		canonical := name
		if isDirectory {
			canonical = strings.TrimSuffix(name, "/")
		}
		if err := validatePPTXPartPath(canonical); err != nil {
			return err
		}
		fold := strings.ToLower(canonical)
		if _, exists := seen[fold]; exists {
			return fmt.Errorf("PPTX 含重复部件 %q", name)
		}
		seen[fold] = struct{}{}
		lower := strings.ToLower(name)
		if strings.Contains(lower, "vbaproject.bin") || strings.Contains(lower, "activex") || strings.Contains(lower, "oleobject") || strings.Contains(lower, "customui") || strings.Contains(lower, "macroenabled") {
			return errors.New("PPTX 含不允许的主动内容部件")
		}
		if isDirectory {
			continue
		}
		if file.UncompressedSize64 > MaxOutputBytes {
			return errors.New("PPTX 部件超过输出上限")
		}
		uncompressedTotal += file.UncompressedSize64
		if uncompressedTotal > maxPPTXUncompressedBytes {
			return fmt.Errorf("PPTX 解压总量超过 %d 字节", maxPPTXUncompressedBytes)
		}
		reader, err := file.Open()
		if err != nil {
			return fmt.Errorf("读取 PPTX 部件 %q: %w", name, err)
		}
		content, readErr := io.ReadAll(io.LimitReader(reader, MaxOutputBytes+1))
		closeErr := reader.Close()
		if readErr != nil {
			return readErr
		}
		if closeErr != nil {
			return closeErr
		}
		if len(content) > MaxOutputBytes {
			return errors.New("PPTX 部件超过输出上限")
		}
		parts[name] = content
	}
	for _, required := range []string{"[Content_Types].xml", "_rels/.rels", "ppt/presentation.xml", "ppt/_rels/presentation.xml.rels"} {
		if _, exists := parts[required]; !exists {
			return fmt.Errorf("PPTX 缺少必需部件 %s", required)
		}
	}
	slideNumbers := make(map[int]struct{})
	for name := range parts {
		match := pptxSlidePartPattern.FindStringSubmatch(name)
		if match == nil {
			continue
		}
		var number int
		if _, err := fmt.Sscanf(match[1], "%d", &number); err != nil {
			return errors.New("PPTX 幻灯片部件编号无效")
		}
		if _, exists := slideNumbers[number]; exists {
			return errors.New("PPTX 含重复幻灯片编号")
		}
		slideNumbers[number] = struct{}{}
	}
	if len(slideNumbers) != expectedSlides {
		return fmt.Errorf("PPTX 幻灯片数量不符：got %d, want %d", len(slideNumbers), expectedSlides)
	}
	for number := 1; number <= expectedSlides; number++ {
		if _, exists := slideNumbers[number]; !exists {
			return fmt.Errorf("PPTX 缺少幻灯片部件 slide%d.xml", number)
		}
	}
	for name, content := range parts {
		lower := strings.ToLower(name)
		if !strings.HasSuffix(lower, ".xml") && !strings.HasSuffix(lower, ".rels") {
			continue
		}
		if err := inspectPPTXXML(name, content); err != nil {
			return err
		}
	}
	if err := inspectPPTXContentTypes(parts["[Content_Types].xml"], parts); err != nil {
		return err
	}
	rootRels, err := inspectPPTRelationships("_rels/.rels", parts["_rels/.rels"], "", parts)
	if err != nil {
		return err
	}
	presentationPart, err := inspectPPTXOfficeDocumentRoot(rootRels)
	if err != nil {
		return err
	}
	return inspectPPTXPresentationStructure(ctx, presentationPart, expectedSlides, parts)
}

func validatePPTXPartPath(name string) error {
	if strings.TrimSpace(name) == "" || strings.ContainsAny(name, `\`+"\x00") || path.IsAbs(name) || regexpWindowsVolume.MatchString(name) {
		return fmt.Errorf("PPTX 部件路径非法: %q", name)
	}
	if clean := path.Clean(name); clean != name || !fs.ValidPath(name) || name == "." {
		return fmt.Errorf("PPTX 部件路径未规范化: %q", name)
	}
	return nil
}

func inspectPPTXXML(name string, data []byte) error {
	if hasXMLDeclaration(data) {
		return fmt.Errorf("PPTX XML 部件 %s 含 DTD 或实体声明", name)
	}
	decoder := xml.NewDecoder(bytes.NewReader(data))
	decoder.Strict = true
	rootCount := 0
	depth := 0
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("PPTX XML 部件 %s 无效: %w", name, err)
		}
		switch token.(type) {
		case xml.StartElement:
			if depth == 0 {
				rootCount++
				if rootCount > 1 {
					return fmt.Errorf("PPTX XML 部件 %s 含多个根元素", name)
				}
			}
			depth++
		case xml.EndElement:
			depth--
			if depth < 0 {
				return fmt.Errorf("PPTX XML 部件 %s 的结束元素多余", name)
			}
		}
	}
	if depth != 0 || rootCount != 1 {
		return fmt.Errorf("PPTX XML 部件 %s 根元素缺失或未闭合", name)
	}
	return nil
}

func inspectPPTXContentTypes(data []byte, parts map[string][]byte) error {
	var contentTypes pptxContentTypes
	if err := xml.Unmarshal(data, &contentTypes); err != nil {
		return fmt.Errorf("解析 [Content_Types].xml: %w", err)
	}
	defaults := make(map[string]string)
	for _, item := range contentTypes.Defaults {
		if item.Extension == "" || strings.ContainsAny(item.Extension, " /\x00") {
			return fmt.Errorf("PPTX 内容类型扩展名无效: %q", item.Extension)
		}
		key := strings.ToLower(item.Extension)
		if _, exists := defaults[key]; exists {
			return fmt.Errorf("PPTX 内容类型扩展名重复: %q", item.Extension)
		}
		if unsafePPTXContentType(item.ContentType) {
			return fmt.Errorf("PPTX 内容类型不允许: %q", item.ContentType)
		}
		defaults[key] = item.ContentType
	}
	overrides := make(map[string]string)
	for _, item := range contentTypes.Overrides {
		if !strings.HasPrefix(item.PartName, "/") || strings.Count(item.PartName, "/") < 2 {
			return fmt.Errorf("PPTX Override PartName 无效: %q", item.PartName)
		}
		partName := strings.TrimPrefix(item.PartName, "/")
		if err := validatePPTXPartPath(partName); err != nil {
			return err
		}
		if _, exists := parts[partName]; !exists {
			return fmt.Errorf("PPTX Override 指向缺失部件 %q", partName)
		}
		key := strings.ToLower(partName)
		if _, exists := overrides[key]; exists {
			return fmt.Errorf("PPTX 部件内容类型重复: %q", partName)
		}
		if unsafePPTXContentType(item.ContentType) {
			return fmt.Errorf("PPTX 内容类型不允许: %q", item.ContentType)
		}
		overrides[key] = item.ContentType
	}
	for partName := range parts {
		key := strings.ToLower(partName)
		contentType := overrides[key]
		if contentType == "" {
			extension := strings.TrimPrefix(path.Ext(partName), ".")
			contentType = defaults[strings.ToLower(extension)]
		}
		if contentType == "" {
			return fmt.Errorf("PPTX 部件缺少内容类型: %q", partName)
		}
		if unsafePPTXContentType(contentType) {
			return fmt.Errorf("PPTX 内容类型不允许: %q", contentType)
		}
	}
	return nil
}

func unsafePPTXContentType(contentType string) bool {
	lower := strings.ToLower(contentType)
	return lower == "" || strings.Contains(lower, "vba") || strings.Contains(lower, "macroenabled") || strings.Contains(lower, "activex") || strings.Contains(lower, "oleobject") || strings.Contains(lower, "customui")
}

func inspectPPTRelationships(name string, data []byte, sourcePart string, parts map[string][]byte) (map[string]pptxRelationshipXML, error) {
	var relationships pptxRelationships
	if err := xml.Unmarshal(data, &relationships); err != nil {
		return nil, fmt.Errorf("解析 %s: %w", name, err)
	}
	result := make(map[string]pptxRelationshipXML, len(relationships.Relationships))
	for _, relationship := range relationships.Relationships {
		if relationship.ID == "" || relationship.Type == "" || relationship.Target == "" {
			return nil, fmt.Errorf("%s 含无效关系", name)
		}
		if _, exists := result[relationship.ID]; exists {
			return nil, fmt.Errorf("%s 含重复关系 ID %q", name, relationship.ID)
		}
		mode := strings.ToLower(relationship.TargetMode)
		if mode == "external" {
			if !strings.HasSuffix(strings.ToLower(relationship.Type), "/hyperlink") || !validLinkScheme(relationship.Target) {
				return nil, fmt.Errorf("%s 含不允许的外部关系", name)
			}
			result[relationship.ID] = relationship
			continue
		}
		if mode != "" && mode != "internal" {
			return nil, fmt.Errorf("%s 含未知关系模式 %q", name, relationship.TargetMode)
		}
		resolved, err := resolvePPTXRelationshipTarget(sourcePart, relationship.Target)
		if err != nil {
			return nil, fmt.Errorf("%s 的关系 %q: %w", name, relationship.ID, err)
		}
		if _, exists := parts[resolved]; !exists {
			return nil, fmt.Errorf("%s 的关系 %q 指向缺失部件 %q", name, relationship.ID, resolved)
		}
		relationship.Target = resolved
		result[relationship.ID] = relationship
	}
	return result, nil
}

func resolvePPTXRelationshipTarget(sourcePart, target string) (string, error) {
	unescaped, err := url.PathUnescape(target)
	if err != nil {
		return "", fmt.Errorf("关系目标无法解码: %w", err)
	}
	if strings.TrimSpace(unescaped) == "" || strings.ContainsAny(unescaped, `\`+"\x00") || strings.ContainsAny(unescaped, "?#") || regexpWindowsVolume.MatchString(unescaped) {
		return "", fmt.Errorf("关系目标非法: %q", target)
	}
	if path.IsAbs(unescaped) || strings.HasPrefix(unescaped, "/") {
		return "", fmt.Errorf("关系目标必须是包内相对路径: %q", target)
	}
	base := path.Dir(sourcePart)
	resolved := path.Clean(path.Join(base, unescaped))
	if resolved == "." || !fs.ValidPath(resolved) || strings.HasPrefix(resolved, "../") {
		return "", fmt.Errorf("关系目标越出包内路径: %q", target)
	}
	return resolved, nil
}

func inspectPPTXOfficeDocumentRoot(rootRelationships map[string]pptxRelationshipXML) (string, error) {
	presentationPart := ""
	for _, relationship := range rootRelationships {
		if !strings.HasSuffix(strings.ToLower(relationship.Type), "/officedocument") {
			continue
		}
		if strings.ToLower(relationship.TargetMode) == "external" {
			return "", errors.New("PPTX officeDocument 关系不能是外部目标")
		}
		if presentationPart != "" {
			return "", errors.New("PPTX 包含多个 officeDocument 关系")
		}
		presentationPart = relationship.Target
	}
	if presentationPart != "ppt/presentation.xml" {
		return "", fmt.Errorf("PPTX officeDocument 目标不是 ppt/presentation.xml: %q", presentationPart)
	}
	return presentationPart, nil
}

func inspectPPTXPresentationStructure(ctx Context, presentationPart string, expectedSlides int, parts map[string][]byte) error {
	if err := checkContext(ctx); err != nil {
		return err
	}
	var presentation pptxPresentation
	if err := xml.Unmarshal(parts[presentationPart], &presentation); err != nil {
		return fmt.Errorf("解析 ppt/presentation.xml: %w", err)
	}
	if len(presentation.Slides) != expectedSlides {
		return fmt.Errorf("ppt/presentation.xml 幻灯片引用数量不符：got %d, want %d", len(presentation.Slides), expectedSlides)
	}
	relationshipsPart := path.Join(path.Dir(presentationPart), "_rels", path.Base(presentationPart)+".rels")
	presentationRels, exists := parts[relationshipsPart]
	if !exists {
		return fmt.Errorf("PPTX 缺少 %s", relationshipsPart)
	}
	relationships, err := inspectPPTRelationships(relationshipsPart, presentationRels, presentationPart, parts)
	if err != nil {
		return err
	}
	if len(presentation.Masters) < 1 {
		return errors.New("PPTX presentation 缺少幻灯片母版引用")
	}
	masterIDs := make(map[uint32]struct{}, len(presentation.Masters))
	for _, master := range presentation.Masters {
		if master.ID < 256 {
			return fmt.Errorf("PPTX 母版 ID 无效: %d", master.ID)
		}
		if _, exists := masterIDs[master.ID]; exists {
			return fmt.Errorf("PPTX 母版 ID 重复: %d", master.ID)
		}
		masterIDs[master.ID] = struct{}{}
		relationship, exists := relationships[master.RID]
		if !exists || !strings.HasSuffix(strings.ToLower(relationship.Type), "/slidemaster") {
			return fmt.Errorf("PPTX 母版关系缺失或类型错误: %q", master.RID)
		}
		if err := inspectPPTXPartRoot("slide master", parts[relationship.Target], pptxPresentationNamespace, "sldMaster"); err != nil {
			return err
		}
		if err := inspectPPTXMasterParts(relationship.Target, parts); err != nil {
			return err
		}
	}
	slideIDs := make(map[uint32]struct{}, len(presentation.Slides))
	layoutParts := make(map[string]struct{})
	for index, slide := range presentation.Slides {
		if index > 0 && index%16 == 0 {
			if err := checkContext(ctx); err != nil {
				return err
			}
		}
		if slide.ID < 256 {
			return fmt.Errorf("PPTX 幻灯片 ID 无效: %d", slide.ID)
		}
		if _, exists := slideIDs[slide.ID]; exists {
			return fmt.Errorf("PPTX 幻灯片 ID 重复: %d", slide.ID)
		}
		slideIDs[slide.ID] = struct{}{}
		relationship, exists := relationships[slide.RID]
		expectedPart := fmt.Sprintf("ppt/slides/slide%d.xml", index+1)
		if !exists || !strings.HasSuffix(strings.ToLower(relationship.Type), "/slide") || relationship.Target != expectedPart {
			return fmt.Errorf("PPTX 幻灯片 %d 的关系缺失、类型错误或目标错误: id=%q", index+1, slide.RID)
		}
		if err := inspectPPTXPartRoot(expectedPart, parts[expectedPart], pptxPresentationNamespace, "sld"); err != nil {
			return err
		}
		layout, err := inspectPPTXSlideLayout(expectedPart, parts)
		if err != nil {
			return err
		}
		layoutParts[layout] = struct{}{}
	}
	for layoutPart := range layoutParts {
		if err := inspectPPTXLayoutBackReference(layoutPart, parts); err != nil {
			return err
		}
	}
	return nil
}

func inspectPPTXPartRoot(partDescription string, data []byte, namespace, local string) error {
	var root struct {
		XMLName xml.Name
	}
	if err := xml.Unmarshal(data, &root); err != nil {
		return fmt.Errorf("解析 %s: %w", partDescription, err)
	}
	if root.XMLName.Space != namespace || root.XMLName.Local != local {
		return fmt.Errorf("%s 根元素必须是 {%s}%s，实际为 {%s}%s", partDescription, namespace, local, root.XMLName.Space, root.XMLName.Local)
	}
	return nil
}

func inspectPPTXMasterParts(masterPart string, parts map[string][]byte) error {
	masterRelsPart := path.Join(path.Dir(masterPart), "_rels", path.Base(masterPart)+".rels")
	masterRels, exists := parts[masterRelsPart]
	if !exists {
		return fmt.Errorf("PPTX 缺少母版关系部件 %s", masterRelsPart)
	}
	relationships, err := inspectPPTRelationships(masterRelsPart, masterRels, masterPart, parts)
	if err != nil {
		return err
	}
	layoutCount := 0
	themeCount := 0
	for _, relationship := range relationships {
		relationshipType := strings.ToLower(relationship.Type)
		switch {
		case strings.HasSuffix(relationshipType, "/slidelayout"):
			layoutCount++
			if err := inspectPPTXPartRoot(relationship.Target, parts[relationship.Target], pptxPresentationNamespace, "sldLayout"); err != nil {
				return err
			}
		case strings.HasSuffix(relationshipType, "/theme"):
			themeCount++
			if err := inspectPPTXPartRoot(relationship.Target, parts[relationship.Target], pptxDrawingNamespace, "theme"); err != nil {
				return err
			}
		}
	}
	if layoutCount == 0 || themeCount == 0 {
		return fmt.Errorf("PPTX 母版 %s 必须同时引用 slideLayout 与 theme", masterPart)
	}
	return nil
}

func inspectPPTXSlideLayout(slidePart string, parts map[string][]byte) (string, error) {
	relationshipsPart := path.Join(path.Dir(slidePart), "_rels", path.Base(slidePart)+".rels")
	relationshipData, exists := parts[relationshipsPart]
	if !exists {
		return "", fmt.Errorf("PPTX 缺少幻灯片关系部件 %s", relationshipsPart)
	}
	relationships, err := inspectPPTRelationships(relationshipsPart, relationshipData, slidePart, parts)
	if err != nil {
		return "", err
	}
	layoutPart := ""
	for _, relationship := range relationships {
		if strings.HasSuffix(strings.ToLower(relationship.Type), "/slidelayout") {
			if layoutPart != "" {
				return "", fmt.Errorf("PPTX 幻灯片 %s 包含多个 slideLayout 关系", slidePart)
			}
			layoutPart = relationship.Target
		}
	}
	if layoutPart == "" {
		return "", fmt.Errorf("PPTX 幻灯片 %s 缺少 slideLayout 关系", slidePart)
	}
	if err := inspectPPTXPartRoot(layoutPart, parts[layoutPart], pptxPresentationNamespace, "sldLayout"); err != nil {
		return "", err
	}
	return layoutPart, nil
}

func inspectPPTXLayoutBackReference(layoutPart string, parts map[string][]byte) error {
	relationshipsPart := path.Join(path.Dir(layoutPart), "_rels", path.Base(layoutPart)+".rels")
	relationshipData, exists := parts[relationshipsPart]
	if !exists {
		return fmt.Errorf("PPTX 缺少版式关系部件 %s", relationshipsPart)
	}
	relationships, err := inspectPPTRelationships(relationshipsPart, relationshipData, layoutPart, parts)
	if err != nil {
		return err
	}
	for _, relationship := range relationships {
		if strings.HasSuffix(strings.ToLower(relationship.Type), "/slidemaster") {
			if err := inspectPPTXPartRoot(relationship.Target, parts[relationship.Target], pptxPresentationNamespace, "sldMaster"); err != nil {
				return err
			}
			return nil
		}
	}
	return fmt.Errorf("PPTX 版式 %s 缺少 slideMaster 关系", layoutPart)
}
