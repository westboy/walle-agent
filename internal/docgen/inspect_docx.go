package docgen

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

var docxDangerousFieldPattern = regexp.MustCompile(`(?i)(?:INCLUDEPICTURE|INCLUDETEXT|INCLUDEFILE|INSERTFILE|DDEAUTO|\bDDE\b|\bLINK\b)`)

var docxChildOrder = map[string]map[string]int{
	"pPr": {
		"pStyle": 10, "keepNext": 20, "keepLines": 30, "pageBreakBefore": 40, "numPr": 50,
		"pBdr": 60, "shd": 70, "spacing": 80, "ind": 90, "contextualSpacing": 100,
		"jc": 110, "outlineLvl": 120,
	},
	"rPr": {
		"rStyle": 10, "rFonts": 20, "b": 30, "bCs": 40, "i": 50, "iCs": 60, "strike": 70,
		"color": 80, "sz": 90, "szCs": 100, "highlight": 110, "u": 120, "bdr": 130, "shd": 140,
	},
	"tcPr":  {"tcW": 10, "shd": 20, "vAlign": 30},
	"tblPr": {"tblW": 10, "tblBorders": 20, "tblCellMar": 30, "tblLook": 40},
	"sectPr": {
		"headerReference": 10, "footerReference": 20, "pgSz": 30, "pgMar": 40,
		"cols": 50, "docGrid": 60,
	},
	"settings": {"zoom": 10, "defaultTabStop": 20, "updateFields": 90},
	"style":    {"name": 10, "basedOn": 20, "next": 30, "qFormat": 40, "pPr": 50, "rPr": 60},
}

// inspectDOCX 在返回字节前重新打开 ZIP，避免把结构损坏或悬空关系的产物交给调用方。
func inspectDOCX(data []byte) ([]Issue, error) {
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("重新打开 DOCX: %w", err)
	}
	parts := make(map[string][]byte, len(reader.File))
	for _, file := range reader.File {
		if file.FileInfo().IsDir() {
			continue
		}
		if _, exists := parts[file.Name]; exists {
			return nil, fmt.Errorf("DOCX 含重复部件 %q", file.Name)
		}
		if err := validateDOCXPartPath(file.Name); err != nil {
			return nil, err
		}
		if file.UncompressedSize64 > MaxOutputBytes {
			return nil, errors.New("DOCX 部件超过输出上限")
		}
		reader, err := file.Open()
		if err != nil {
			return nil, fmt.Errorf("读取 DOCX 部件 %q: %w", file.Name, err)
		}
		content, readErr := io.ReadAll(io.LimitReader(reader, MaxOutputBytes+1))
		closeErr := reader.Close()
		if readErr != nil {
			return nil, readErr
		}
		if closeErr != nil {
			return nil, closeErr
		}
		if len(content) > MaxOutputBytes {
			return nil, errors.New("DOCX 部件超过输出上限")
		}
		parts[file.Name] = content
	}
	return inspectDOCXParts(parts)
}

func inspectDOCXParts(parts map[string][]byte) ([]Issue, error) {
	for _, required := range []string{"[Content_Types].xml", "_rels/.rels", "word/document.xml", "word/styles.xml", "word/settings.xml"} {
		if _, exists := parts[required]; !exists {
			return nil, fmt.Errorf("DOCX 缺少必需部件 %s", required)
		}
	}
	warnings, err := inspectXMLParts(parts)
	if err != nil {
		return nil, err
	}
	relationships, err := inspectRelationshipClosure(parts)
	if err != nil {
		return nil, err
	}
	if err := inspectRelationshipReferences(parts, relationships); err != nil {
		return nil, err
	}
	if err := inspectContentTypes(parts); err != nil {
		return nil, err
	}
	return warnings, nil
}

func inspectXMLParts(parts map[string][]byte) ([]Issue, error) {
	names := make([]string, 0, len(parts))
	for name := range parts {
		names = append(names, name)
	}
	sort.Strings(names)
	var warnings []Issue
	seenPlaceholders := make(map[string]struct{})
	docProperties := make(map[int]string)
	for _, name := range names {
		data := parts[name]
		if !isDOCXXMLPart(name) {
			continue
		}
		if hasXMLDeclaration(data) {
			return nil, fmt.Errorf("DOCX 部件 %s 含 DTD", name)
		}
		decoder := xml.NewDecoder(bytes.NewReader(data))
		decoder.Strict = true
		var stack []string
		var lastRanks []int
		rootCount := 0
		var fields strings.Builder
		var visibleText strings.Builder
		for {
			token, err := decoder.Token()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return nil, fmt.Errorf("DOCX XML 部件 %s 无效: %w", name, err)
			}
			switch value := token.(type) {
			case xml.StartElement:
				if len(stack) == 0 {
					rootCount++
					if rootCount > 1 {
						return nil, fmt.Errorf("DOCX XML 部件 %s 含多个根元素", name)
					}
					if expected, exists := expectedDOCXRootNamespace(name); exists && value.Name.Space != expected {
						return nil, fmt.Errorf("DOCX 部件 %s 根命名空间错误", name)
					}
				}
				local := value.Name.Local
				if local == "attachedTemplate" {
					return nil, fmt.Errorf("DOCX 部件 %s 仍含 attachedTemplate", name)
				}
				if local == "docPr" && value.Name.Space == docxDrawingNS {
					for _, attr := range value.Attr {
						if attr.Name.Local == "id" {
							id, err := strconv.Atoi(attr.Value)
							if err != nil || id < 0 {
								return nil, fmt.Errorf("DOCX 部件 %s 的 docPr id 无效", name)
							}
							if previous, exists := docProperties[id]; exists {
								return nil, fmt.Errorf("DOCX docPr id %d 在 %s 与 %s 重复", id, previous, name)
							}
							docProperties[id] = name
						}
					}
				}
				if len(stack) > 0 {
					parent := stack[len(stack)-1]
					if order, exists := docxChildOrder[parent]; exists {
						if rank, known := order[local]; known {
							if rank < lastRanks[len(lastRanks)-1] {
								return nil, fmt.Errorf("DOCX 部件 %s 的 %s 子元素顺序不符合 schema", name, parent)
							}
							lastRanks[len(lastRanks)-1] = rank
						}
					}
				}
				if local == "instrText" || local == "fldSimple" {
					if local == "fldSimple" {
						for _, attr := range value.Attr {
							if attr.Name.Local == "instr" {
								fields.WriteString(attr.Value)
								fields.WriteByte(' ')
							}
						}
					}
				}
				stack = append(stack, local)
				lastRanks = append(lastRanks, 0)
			case xml.EndElement:
				if len(stack) == 0 {
					return nil, fmt.Errorf("DOCX XML 部件 %s 的结束元素多余", name)
				}
				stack = stack[:len(stack)-1]
				lastRanks = lastRanks[:len(lastRanks)-1]
			case xml.CharData:
				if len(stack) > 0 && stack[len(stack)-1] == "instrText" {
					fields.Write(value)
				}
				visibleText.Write(value)
			}
		}
		if len(stack) != 0 || rootCount != 1 {
			return nil, fmt.Errorf("DOCX XML 部件 %s 根元素缺失或未闭合", name)
		}
		for _, match := range placeholderPattern.FindAllStringSubmatch(visibleText.String(), -1) {
			placeholder := match[1]
			if placeholder == "walle:body" {
				return nil, fmt.Errorf("DOCX 部件 %s 残留正文占位符", name)
			}
			if _, exists := seenPlaceholders[placeholder]; !exists {
				seenPlaceholders[placeholder] = struct{}{}
				warnings = append(warnings, Issue{Path: "template", Code: "placeholder_leftover", Message: "模板包含未提供的占位符 " + placeholder + "，请确认是否需要补充内容"})
			}
		}
		if docxDangerousFieldPattern.MatchString(fields.String()) {
			return nil, fmt.Errorf("DOCX 部件 %s 含危险域代码", name)
		}
	}
	return warnings, nil
}

func expectedDOCXRootNamespace(name string) (string, bool) {
	switch name {
	case "[Content_Types].xml":
		return docxContentTypesNS, true
	case "_rels/.rels":
		return docxPackageRelNS, true
	case "docProps/core.xml":
		return docxCoreNS, true
	case "docProps/app.xml":
		return docxExtendedPropNS, true
	case "word/document.xml", "word/styles.xml", "word/settings.xml", "word/numbering.xml", "word/fontTable.xml":
		return docxNamespace, true
	}
	if isTemplateHeaderFooter(name) {
		return docxNamespace, true
	}
	if strings.HasSuffix(strings.ToLower(name), ".rels") {
		return docxPackageRelNS, true
	}
	return "", false
}

func inspectRelationshipClosure(parts map[string][]byte) (map[string][]docxRelationship, error) {
	result := make(map[string][]docxRelationship)
	for name, data := range parts {
		if !strings.HasSuffix(strings.ToLower(name), ".rels") {
			continue
		}
		var relationships docxRelationships
		if err := xml.Unmarshal(data, &relationships); err != nil {
			return nil, fmt.Errorf("DOCX 关系部件 %s 无效: %w", name, err)
		}
		source := relationshipSourcePart(name)
		ids := make(map[string]struct{}, len(relationships.Relationships))
		for _, relationship := range relationships.Relationships {
			if relationship.ID == "" || relationship.Type == "" || relationship.Target == "" {
				return nil, fmt.Errorf("DOCX 关系部件 %s 含空字段", name)
			}
			if unsafeDOCXRelationshipType(relationship.Type) {
				return nil, fmt.Errorf("DOCX 关系部件 %s 含主动内容关系", name)
			}
			if _, exists := ids[relationship.ID]; exists {
				return nil, fmt.Errorf("DOCX 关系部件 %s 的关系 ID %s 重复", name, relationship.ID)
			}
			ids[relationship.ID] = struct{}{}
			if relationship.Mode == "External" {
				if !strings.HasSuffix(relationship.Type, "/hyperlink") || !safeDOCXExternalTarget(relationship.Target) {
					return nil, fmt.Errorf("DOCX 关系部件 %s 含不允许的外部关系", name)
				}
				continue
			}
			if relationship.Mode != "" && relationship.Mode != "Internal" {
				return nil, fmt.Errorf("DOCX 关系部件 %s 的 TargetMode 无效", name)
			}
			target, err := relationshipTargetPart(source, relationship.Target)
			if err != nil {
				return nil, fmt.Errorf("DOCX 关系部件 %s: %w", name, err)
			}
			if _, exists := parts[target]; !exists {
				return nil, fmt.Errorf("DOCX 关系部件 %s 的目标 %s 不存在", name, target)
			}
		}
		result[source] = relationships.Relationships
	}
	return result, nil
}

func inspectRelationshipReferences(parts map[string][]byte, relationships map[string][]docxRelationship) error {
	for name, data := range parts {
		if !isDOCXXMLPart(name) || strings.HasSuffix(strings.ToLower(name), ".rels") {
			continue
		}
		available := make(map[string]struct{}, len(relationships[name]))
		for _, relationship := range relationships[name] {
			available[relationship.ID] = struct{}{}
		}
		decoder := xml.NewDecoder(bytes.NewReader(data))
		decoder.Strict = true
		for {
			token, err := decoder.Token()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return err
			}
			start, ok := token.(xml.StartElement)
			if !ok {
				continue
			}
			for _, attr := range start.Attr {
				if attr.Name.Space != docxRelNamespace || !oneOf(attr.Name.Local, "id", "embed", "link") {
					continue
				}
				if _, exists := available[attr.Value]; !exists {
					return fmt.Errorf("DOCX 部件 %s 引用了不存在的关系 %s", name, attr.Value)
				}
			}
		}
	}
	return nil
}

func inspectContentTypes(parts map[string][]byte) error {
	data, exists := parts["[Content_Types].xml"]
	if !exists {
		return errors.New("DOCX 缺少 [Content_Types].xml")
	}
	var contentTypes docxContentTypes
	if err := xml.Unmarshal(data, &contentTypes); err != nil {
		return fmt.Errorf("DOCX 内容类型无效: %w", err)
	}
	defaults := make(map[string]string)
	overrides := make(map[string]string)
	for _, item := range contentTypes.Defaults {
		extension := strings.ToLower(item.Extension)
		if _, exists := defaults[extension]; exists {
			return fmt.Errorf("DOCX 内容类型 Default 重复: %s", extension)
		}
		defaults[extension] = item.ContentType
	}
	for _, item := range contentTypes.Overrides {
		if _, exists := overrides[item.PartName]; exists {
			return fmt.Errorf("DOCX 内容类型 Override 重复: %s", item.PartName)
		}
		if _, exists := parts[strings.TrimPrefix(item.PartName, "/")]; !exists {
			return fmt.Errorf("DOCX 内容类型指向不存在的部件 %s", item.PartName)
		}
		overrides[item.PartName] = item.ContentType
	}
	for name := range parts {
		if name == "[Content_Types].xml" {
			continue
		}
		if _, exists := overrides["/"+name]; exists {
			continue
		}
		extension := strings.ToLower(strings.TrimPrefix(path.Ext(name), "."))
		if _, exists := defaults[extension]; !exists {
			return fmt.Errorf("DOCX 部件 %s 缺少内容类型", name)
		}
	}
	return nil
}

func validateDOCXPartPath(name string) error {
	if strings.TrimSpace(name) == "" || strings.ContainsAny(name, "\\\x00") || path.IsAbs(name) || regexpWindowsVolume.MatchString(name) {
		return fmt.Errorf("DOCX 部件路径非法: %q", name)
	}
	clean := path.Clean(name)
	if clean != name || !fs.ValidPath(name) || name == "." {
		return fmt.Errorf("DOCX 部件路径未规范化: %q", name)
	}
	return nil
}

var regexpWindowsVolume = regexp.MustCompile(`^[A-Za-z]:`)

func relationshipSourcePart(relsPath string) string {
	if relsPath == "_rels/.rels" {
		return ""
	}
	directory := path.Dir(path.Dir(relsPath))
	base := path.Base(relsPath)
	return path.Join(directory, strings.TrimSuffix(base, ".rels"))
}

func relationshipPartPath(source string) string {
	if source == "" {
		return "_rels/.rels"
	}
	return path.Join(path.Dir(source), "_rels", path.Base(source)+".rels")
}

func relationshipTargetPart(source, target string) (string, error) {
	if strings.ContainsAny(target, "\\\x00") {
		return "", errors.New("关系目标含非法字符")
	}
	parsed, err := url.Parse(target)
	if err != nil {
		return "", fmt.Errorf("关系目标无效: %w", err)
	}
	if parsed.IsAbs() || parsed.Host != "" || parsed.RawQuery != "" {
		return "", errors.New("内部关系目标必须是包内相对路径")
	}
	targetPath := parsed.Path
	if targetPath == "" && parsed.Fragment != "" {
		if source == "" {
			return "", errors.New("包级关系不能只包含书签锚点")
		}
		return source, nil
	}
	if strings.HasPrefix(targetPath, "/") {
		targetPath = strings.TrimPrefix(targetPath, "/")
	}
	if source != "" && !strings.HasPrefix(targetPath, "/") {
		targetPath = path.Join(path.Dir(source), targetPath)
	}
	targetPath = path.Clean(targetPath)
	if err := validateDOCXPartPath(targetPath); err != nil {
		return "", err
	}
	return targetPath, nil
}

func safeDOCXExternalTarget(target string) bool {
	return validLinkScheme(target)
}

func isDOCXXMLPart(name string) bool {
	lower := strings.ToLower(name)
	return lower == "[content_types].xml" || strings.HasSuffix(lower, ".xml") || strings.HasSuffix(lower, ".rels")
}

func hasXMLDeclaration(data []byte) bool {
	upper := bytes.ToUpper(data)
	return bytes.Contains(upper, []byte("<!DOCTYPE")) || bytes.Contains(upper, []byte("<!ENTITY"))
}

func writeReproducibleDOCX(parts map[string][]byte) ([]byte, error) {
	names := make([]string, 0, len(parts))
	total := int64(0)
	for name, data := range parts {
		if err := validateDOCXPartPath(name); err != nil {
			return nil, err
		}
		names = append(names, name)
		total += int64(len(data))
	}
	if total > MaxOutputBytes {
		return nil, errors.New("DOCX 输出超过 150 MiB")
	}
	sort.Strings(names)
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	for _, name := range names {
		header := &zip.FileHeader{Name: name, Method: zip.Deflate}
		header.SetModTime(time.Date(1980, 1, 1, 0, 0, 0, 0, time.UTC))
		header.SetMode(0o644)
		entry, err := writer.CreateHeader(header)
		if err != nil {
			return nil, err
		}
		if _, err := entry.Write(parts[name]); err != nil {
			return nil, err
		}
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	if outputTooLarge(buffer.Bytes()) {
		return nil, errors.New("DOCX 输出超过 150 MiB")
	}
	return buffer.Bytes(), nil
}
