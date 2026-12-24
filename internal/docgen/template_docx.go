package docgen

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"path"
	"sort"
	"strconv"
	"strings"
)

const docxBodyPlaceholder = "{{walle:body}}"

type docxTemplate struct {
	Parts          map[string][]byte
	Document       *xmlNode
	Body           *xmlNode
	Section        *xmlNode
	Warnings       []Issue
	HasBodyMarker  bool
	HasSectionRefs bool
}

func loadDOCXTemplate(data []byte) (*docxTemplate, error) {
	if len(data) > MaxTemplateBytes {
		return nil, fmt.Errorf("%w: 模板文件超过 20 MiB", ErrTemplateInvalid)
	}
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("%w: 模板 ZIP 损坏: %v", ErrTemplateInvalid, err)
	}
	if len(archive.File) > MaxTemplateEntries {
		return nil, fmt.Errorf("%w: 模板条目超过 %d 个", ErrTemplateInvalid, MaxTemplateEntries)
	}
	all := make(map[string][]byte, len(archive.File))
	names := make(map[string]struct{}, len(archive.File))
	total := int64(0)
	for _, file := range archive.File {
		pathName := strings.TrimSuffix(file.Name, "/")
		if err := validateDOCXPartPath(pathName); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrTemplateInvalid, err)
		}
		if file.FileInfo().IsDir() {
			continue
		}
		if err := validateDOCXPartPath(file.Name); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrTemplateInvalid, err)
		}
		key := strings.ToLower(file.Name)
		if _, exists := names[key]; exists {
			return nil, fmt.Errorf("%w: 模板包含重复部件 %s", ErrTemplateInvalid, file.Name)
		}
		names[key] = struct{}{}
		if unsafeDOCXPartName(file.Name) {
			return nil, fmt.Errorf("%w: 模板包含可执行或宏部件 %s", ErrTemplateInvalid, file.Name)
		}
		if file.UncompressedSize64 > MaxTemplateEntryBytes {
			return nil, fmt.Errorf("%w: 模板部件 %s 超过 20 MiB", ErrTemplateInvalid, file.Name)
		}
		reader, err := file.Open()
		if err != nil {
			return nil, fmt.Errorf("%w: 无法读取模板部件 %s", ErrTemplateInvalid, file.Name)
		}
		content, readErr := io.ReadAll(io.LimitReader(reader, MaxTemplateEntryBytes+1))
		closeErr := reader.Close()
		if readErr != nil {
			return nil, fmt.Errorf("%w: 模板部件 %s 读取失败", ErrTemplateInvalid, file.Name)
		}
		if closeErr != nil {
			return nil, fmt.Errorf("%w: 模板部件 %s 关闭失败", ErrTemplateInvalid, file.Name)
		}
		if len(content) > MaxTemplateEntryBytes {
			return nil, fmt.Errorf("%w: 模板部件 %s 超过 20 MiB", ErrTemplateInvalid, file.Name)
		}
		total += int64(len(content))
		if total > MaxTemplateUnpacked {
			return nil, fmt.Errorf("%w: 模板解压总量超过 80 MiB", ErrTemplateInvalid)
		}
		if isDOCXXMLPart(file.Name) && hasXMLDeclaration(content) {
			return nil, fmt.Errorf("%w: 模板部件 %s 含 DTD 或实体声明", ErrTemplateInvalid, file.Name)
		}
		all[file.Name] = content
	}
	for _, required := range []string{"[Content_Types].xml", "_rels/.rels", "word/document.xml"} {
		if _, exists := all[required]; !exists {
			return nil, fmt.Errorf("%w: 模板缺少必需部件 %s", ErrTemplateInvalid, required)
		}
	}
	if err := validateTemplateContentTypes(all["[Content_Types].xml"]); err != nil {
		return nil, err
	}
	if err := validateTemplateRootRelationships(all); err != nil {
		return nil, err
	}
	retained, err := templateRelationshipClosure(all)
	if err != nil {
		return nil, err
	}
	for name, content := range retained {
		if isDOCXXMLPart(name) {
			if err := validateTemplateXML(name, content); err != nil {
				return nil, err
			}
		}
	}
	template := &docxTemplate{Parts: retained}
	documentDecoder := xml.NewDecoder(bytes.NewReader(retained["word/document.xml"]))
	documentDecoder.Strict = true
	firstToken, err := documentDecoder.Token()
	if err != nil {
		return nil, fmt.Errorf("%w: word/document.xml 无效: %v", ErrTemplateInvalid, err)
	}
	if root, ok := firstToken.(xml.StartElement); !ok || root.Name.Space != docxNamespace || root.Name.Local != "document" {
		return nil, fmt.Errorf("%w: word/document.xml 根元素或命名空间无效", ErrTemplateInvalid)
	}
	template.Document, err = parseXMLNode(retained["word/document.xml"])
	if err != nil {
		return nil, fmt.Errorf("%w: word/document.xml 无效: %v", ErrTemplateInvalid, err)
	}
	template.Body = template.Document.direct("body")
	if template.Body == nil {
		return nil, fmt.Errorf("%w: 模板正文缺少 w:body", ErrTemplateInvalid)
	}
	template.Section = template.Body.direct("sectPr")
	template.HasSectionRefs = template.Section != nil && (len(template.Section.descendants("headerReference")) > 0 || len(template.Section.descendants("footerReference")) > 0)
	if err := stripAttachedTemplate(template); err != nil {
		return nil, err
	}
	relationships, err := inspectRelationshipClosure(template.Parts)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrTemplateInvalid, err)
	}
	if err := inspectRelationshipReferences(template.Parts, relationships); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrTemplateInvalid, err)
	}
	return template, nil
}

func unsafeDOCXPartName(name string) bool {
	lower := strings.ToLower(name)
	if strings.Contains(lower, "vbaproject.bin") || strings.Contains(lower, "activex/") || strings.Contains(lower, "oleobject") || strings.Contains(lower, "customui/") || strings.Contains(lower, "macroenabled") {
		return true
	}
	return strings.HasSuffix(lower, ".bin") || strings.HasSuffix(lower, ".docm") || strings.HasSuffix(lower, ".dotm")
}

func validateTemplateContentTypes(data []byte) error {
	var contentTypes docxContentTypes
	if err := xml.Unmarshal(data, &contentTypes); err != nil {
		return fmt.Errorf("%w: [Content_Types].xml 无效: %v", ErrTemplateInvalid, err)
	}
	for _, item := range contentTypes.Defaults {
		if unsafeDOCXContentType(item.ContentType) {
			return fmt.Errorf("%w: 模板声明了主动或宏内容类型", ErrTemplateInvalid)
		}
	}
	for _, item := range contentTypes.Overrides {
		if unsafeDOCXContentType(item.ContentType) {
			return fmt.Errorf("%w: 模板声明了主动或宏内容类型", ErrTemplateInvalid)
		}
	}
	return nil
}

func unsafeDOCXContentType(contentType string) bool {
	lower := strings.ToLower(contentType)
	for _, marker := range []string{"macroenabled", "vbaproject", "activex", "oleobject", "customui"} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func unsafeDOCXRelationshipType(relationshipType string) bool {
	lower := strings.ToLower(relationshipType)
	for _, marker := range []string{"vbaproject", "activex", "oleobject", "customui", "/control"} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func validateTemplateRootRelationships(parts map[string][]byte) error {
	var relationships docxRelationships
	if err := xml.Unmarshal(parts["_rels/.rels"], &relationships); err != nil {
		return fmt.Errorf("%w: 包级关系无效: %v", ErrTemplateInvalid, err)
	}
	for _, relationship := range relationships.Relationships {
		if !strings.HasSuffix(relationship.Type, "/officeDocument") {
			continue
		}
		if relationship.Mode == "External" {
			return fmt.Errorf("%w: officeDocument 关系不能是外部关系", ErrTemplateInvalid)
		}
		target, err := relationshipTargetPart("", relationship.Target)
		if err != nil || target != "word/document.xml" {
			return fmt.Errorf("%w: 模板主文档关系必须指向 word/document.xml", ErrTemplateInvalid)
		}
		return nil
	}
	return fmt.Errorf("%w: 模板缺少 officeDocument 关系", ErrTemplateInvalid)
}

func templateRelationshipClosure(parts map[string][]byte) (map[string][]byte, error) {
	retained := make(map[string][]byte)
	seeds := []string{"[Content_Types].xml", "_rels/.rels", "word/document.xml", "word/styles.xml", "word/fontTable.xml", "word/numbering.xml", "word/settings.xml", "word/webSettings.xml"}
	for name := range parts {
		if strings.HasPrefix(name, "word/theme/") || strings.HasPrefix(name, "docProps/") || isTemplateHeaderFooter(name) {
			seeds = append(seeds, name)
		}
	}
	queue := append([]string(nil), seeds...)
	for len(queue) > 0 {
		name := queue[0]
		queue = queue[1:]
		if _, exists := retained[name]; exists {
			continue
		}
		content, exists := parts[name]
		if !exists {
			if isDOCXPartRelationship(name) || isOptionalTemplateSeed(name) {
				continue
			}
			return nil, fmt.Errorf("%w: 模板缺少种子部件 %s", ErrTemplateInvalid, name)
		}
		retained[name] = content
		if name == "_rels/.rels" {
			if err := queueTemplateRelationships("", parts, retained, &queue); err != nil {
				return nil, err
			}
			continue
		}
		if name == "[Content_Types].xml" {
			continue
		}
		relsName := relationshipPartPath(name)
		relsData, exists := parts[relsName]
		if !exists {
			continue
		}
		retained[relsName] = relsData
		if err := queueTemplateRelationships(name, parts, retained, &queue); err != nil {
			return nil, err
		}
	}
	return retained, nil
}

func queueTemplateRelationships(source string, parts, retained map[string][]byte, queue *[]string) error {
	relsName := relationshipPartPath(source)
	relsData := parts[relsName]
	var relationships docxRelationships
	if err := xml.Unmarshal(relsData, &relationships); err != nil {
		return fmt.Errorf("%w: 关系部件 %s 无效: %v", ErrTemplateInvalid, relsName, err)
	}
	ids := make(map[string]struct{}, len(relationships.Relationships))
	for _, relationship := range relationships.Relationships {
		if relationship.ID == "" || relationship.Type == "" || relationship.Target == "" {
			return fmt.Errorf("%w: 关系部件 %s 含空字段", ErrTemplateInvalid, relsName)
		}
		if unsafeDOCXRelationshipType(relationship.Type) {
			return fmt.Errorf("%w: 关系部件 %s 含主动内容关系", ErrTemplateInvalid, relsName)
		}
		if _, exists := ids[relationship.ID]; exists {
			return fmt.Errorf("%w: 关系部件 %s 的关系 ID 重复", ErrTemplateInvalid, relsName)
		}
		ids[relationship.ID] = struct{}{}
		if relationship.Mode == "External" {
			if source == "word/settings.xml" && strings.HasSuffix(relationship.Type, "/attachedTemplate") {
				continue
			}
			if !strings.HasSuffix(relationship.Type, "/hyperlink") || !safeDOCXExternalTarget(relationship.Target) {
				return fmt.Errorf("%w: 关系部件 %s 含不允许的外部关系", ErrTemplateInvalid, relsName)
			}
			continue
		}
		if relationship.Mode != "" && relationship.Mode != "Internal" {
			return fmt.Errorf("%w: 关系部件 %s 的 TargetMode 无效", ErrTemplateInvalid, relsName)
		}
		target, err := relationshipTargetPart(source, relationship.Target)
		if err != nil {
			return fmt.Errorf("%w: 关系部件 %s: %v", ErrTemplateInvalid, relsName, err)
		}
		if _, exists := parts[target]; !exists {
			return fmt.Errorf("%w: 关系部件 %s 的目标 %s 不存在", ErrTemplateInvalid, relsName, target)
		}
		*queue = append(*queue, target)
	}
	return nil
}

func isTemplateHeaderFooter(name string) bool {
	base := strings.ToLower(path.Base(name))
	directory := strings.ToLower(path.Dir(name))
	if directory != "word" {
		return false
	}
	return (strings.HasPrefix(base, "header") || strings.HasPrefix(base, "footer")) && strings.HasSuffix(base, ".xml")
}

func isOptionalTemplateSeed(name string) bool {
	if name == "word/styles.xml" || name == "word/fontTable.xml" || name == "word/numbering.xml" || name == "word/settings.xml" || name == "word/webSettings.xml" {
		return true
	}
	return strings.HasPrefix(name, "word/theme/") || strings.HasPrefix(name, "docProps/") || isTemplateHeaderFooter(name)
}

func isDOCXPartRelationship(name string) bool {
	return name == "_rels/.rels" || strings.HasSuffix(strings.ToLower(name), ".rels")
}

func validateTemplateXML(name string, data []byte) error {
	decoder := xml.NewDecoder(bytes.NewReader(data))
	decoder.Strict = true
	var fields strings.Builder
	var stack []string
	rootCount := 0
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("%w: XML 部件 %s 无效: %v", ErrTemplateInvalid, name, err)
		}
		switch value := token.(type) {
		case xml.StartElement:
			if len(stack) == 0 {
				rootCount++
				if rootCount > 1 {
					return fmt.Errorf("%w: XML 部件 %s 含多个根元素", ErrTemplateInvalid, name)
				}
			}
			local := strings.ToLower(value.Name.Local)
			if unsafeDOCXXMLElement(local) {
				return fmt.Errorf("%w: XML 部件 %s 含不安全元素 %s", ErrTemplateInvalid, name, value.Name.Local)
			}
			if local == "mailmerge" || local == "savethroughxslt" {
				return fmt.Errorf("%w: 模板设置含邮件合并或 XSLT 执行能力", ErrTemplateInvalid)
			}
			if local == "attachedtemplate" && name != "word/settings.xml" {
				return fmt.Errorf("%w: attachedTemplate 只允许出现在 settings.xml", ErrTemplateInvalid)
			}
			if local == "fldsimple" {
				for _, attr := range value.Attr {
					if attr.Name.Local == "instr" {
						fields.WriteString(attr.Value)
						fields.WriteByte(' ')
					}
				}
			}
			stack = append(stack, local)
		case xml.CharData:
			if len(stack) > 0 && stack[len(stack)-1] == "instrtext" {
				fields.Write(value)
			}
		case xml.Directive:
			return fmt.Errorf("%w: XML 部件 %s 含指令声明", ErrTemplateInvalid, name)
		}
		if _, ok := token.(xml.EndElement); ok {
			if len(stack) == 0 {
				return fmt.Errorf("%w: XML 部件 %s 结束元素多余", ErrTemplateInvalid, name)
			}
			stack = stack[:len(stack)-1]
		}
	}
	if len(stack) != 0 || rootCount != 1 {
		return fmt.Errorf("%w: XML 部件 %s 根元素缺失或未闭合", ErrTemplateInvalid, name)
	}
	if docxDangerousFieldPattern.MatchString(fields.String()) {
		return fmt.Errorf("%w: 模板含可读取本地文件或联网的危险域", ErrTemplateInvalid)
	}
	return nil
}

func unsafeDOCXXMLElement(local string) bool {
	return oneOf(local, "altchunk", "oleobject", "activex", "control", "object")
}

func stripAttachedTemplate(template *docxTemplate) error {
	settings, exists := template.Parts["word/settings.xml"]
	if !exists {
		return nil
	}
	root, err := parseXMLNode(settings)
	if err != nil {
		return fmt.Errorf("%w: settings.xml 无效: %v", ErrTemplateInvalid, err)
	}
	ids := make(map[string]struct{})
	filtered := make([]*xmlNode, 0, len(root.Children))
	for _, child := range root.Children {
		if child.is("attachedTemplate") {
			if id := child.attribute("id"); id != "" {
				ids[id] = struct{}{}
			}
			continue
		}
		filtered = append(filtered, child)
	}
	settingsChanged := len(filtered) != len(root.Children)
	relsName := "word/_rels/settings.xml.rels"
	relsData, hasRels := template.Parts[relsName]
	relationshipsRemoved := false
	if hasRels {
		var relationships docxRelationships
		if err := xml.Unmarshal(relsData, &relationships); err != nil {
			return fmt.Errorf("%w: settings.xml.rels 无效: %v", ErrTemplateInvalid, err)
		}
		filteredRels := make([]docxRelationship, 0, len(relationships.Relationships))
		for _, relationship := range relationships.Relationships {
			_, removeByID := ids[relationship.ID]
			if removeByID || strings.HasSuffix(relationship.Type, "/attachedTemplate") {
				relationshipsRemoved = true
				continue
			}
			filteredRels = append(filteredRels, relationship)
		}
		if relationshipsRemoved {
			relationships.Relationships = filteredRels
			encoded, err := marshalOOXML(relationships)
			if err != nil {
				return err
			}
			template.Parts[relsName] = encoded
		}
	}
	if settingsChanged {
		root.Children = filtered
		encoded, err := encodeXMLNode(root)
		if err != nil {
			return err
		}
		template.Parts["word/settings.xml"] = encoded
	}
	if settingsChanged || relationshipsRemoved {
		template.Warnings = append(template.Warnings, Issue{Path: "template", Code: "template_attached_template_stripped", Message: "已移除模板的外部附加模板引用"})
	}
	return nil
}

func ensureTemplateUpdateFields(parts map[string][]byte) error {
	data, exists := parts["word/settings.xml"]
	if !exists {
		return nil
	}
	root, err := parseXMLNode(data)
	if err != nil {
		return fmt.Errorf("%w: settings.xml 无效: %v", ErrTemplateInvalid, err)
	}
	if existing := root.direct("updateFields"); existing != nil {
		setRawXMLAttribute(existing, "w:val", "true")
	} else {
		node := &xmlNode{Name: xml.Name{Local: "w:updateFields"}, Attrs: []xml.Attr{{Name: xml.Name{Local: "w:val"}, Value: "true"}}}
		index := len(root.Children)
		for i, child := range root.Children {
			if oneOf(child.rawLocal(), "hdrShapeDefaults", "footnotePr", "endnotePr", "compat", "docVars", "rsids", "mathPr", "uiCompat97To2003", "attachedSchema", "themeFontLang", "clrSchemeMapping", "doNotIncludeSubdocsInStats", "doNotAutoCompressPictures", "forceUpgrade", "captions", "readModeInkLockDown", "smartTagType", "schemaLibrary", "shapeDefaults", "doNotEmbedSmartTags", "decimalSymbol", "listSeparator", "extLst") {
				index = i
				break
			}
		}
		children := make([]*xmlNode, 0, len(root.Children)+1)
		children = append(children, root.Children[:index]...)
		children = append(children, node)
		children = append(children, root.Children[index:]...)
		root.Children = children
	}
	encoded, err := encodeXMLNode(root)
	if err != nil {
		return err
	}
	parts["word/settings.xml"] = encoded
	return nil
}

func replaceTemplateBody(template *docxTemplate, generated []docxBodyItem) error {
	generatedNodes := make([]*xmlNode, 0, len(generated))
	for _, item := range generated {
		var node *xmlNode
		var err error
		switch {
		case item.Paragraph != nil:
			data, marshalErr := marshalOOXML(*item.Paragraph)
			if marshalErr != nil {
				return marshalErr
			}
			node, err = parseXMLNode(data)
		case item.Table != nil:
			data, marshalErr := marshalOOXML(*item.Table)
			if marshalErr != nil {
				return marshalErr
			}
			node, err = parseXMLNode(data)
		}
		if err != nil {
			return err
		}
		generatedNodes = append(generatedNodes, node)
	}
	directMarkers := 0
	var allText strings.Builder
	for _, text := range template.Body.descendants("t") {
		allText.WriteString(text.textContent())
	}
	totalMarkers := strings.Count(allText.String(), docxBodyPlaceholder)
	for _, child := range template.Body.Children {
		if child.is("p") && child.paragraphText() == docxBodyPlaceholder {
			directMarkers++
		}
	}
	if totalMarkers > 0 && directMarkers != 1 {
		return fmt.Errorf("%w: {{walle:body}} 必须恰好出现于 body 的直接子段落", ErrTemplateInvalid)
	}
	if totalMarkers == 0 {
		children := make([]*xmlNode, 0, len(generatedNodes)+1)
		if template.Section != nil {
			children = append(children, template.Section)
		}
		template.Body.Children = append(generatedNodes, children...)
		template.HasBodyMarker = false
		return nil
	}
	children := make([]*xmlNode, 0, len(template.Body.Children)+len(generatedNodes))
	for _, child := range template.Body.Children {
		if child.is("p") && child.paragraphText() == docxBodyPlaceholder {
			children = append(children, generatedNodes...)
			continue
		}
		children = append(children, child)
	}
	template.Body.Children = children
	template.HasBodyMarker = true
	return nil
}

func replaceTemplateScalars(root *xmlNode, values map[string]string) {
	if root == nil {
		return
	}
	for _, paragraph := range root.descendants("p") {
		texts := paragraph.descendants("t")
		if len(texts) == 0 {
			continue
		}
		var original strings.Builder
		for _, text := range texts {
			original.WriteString(text.textContent())
		}
		replaced := placeholderPattern.ReplaceAllStringFunc(original.String(), func(match string) string {
			name := match[2 : len(match)-2]
			if value, exists := values[name]; exists {
				return sanitizeXMLText(value)
			}
			return match
		})
		if replaced == original.String() {
			continue
		}
		texts[0].Text = replaced
		setXMLSpace(texts[0], replaced)
		for _, text := range texts[1:] {
			text.Text = ""
			text.Children = nil
		}
	}
}

func setXMLSpace(node *xmlNode, text string) {
	value := ""
	if text != strings.TrimSpace(text) {
		value = "preserve"
	}
	for index := range node.Attrs {
		if node.Attrs[index].Name.Local == "space" || node.Attrs[index].Name.Local == "xml:space" {
			if value == "" {
				node.Attrs = append(node.Attrs[:index], node.Attrs[index+1:]...)
			} else {
				node.Attrs[index].Value = value
			}
			return
		}
	}
	if value != "" {
		node.Attrs = append(node.Attrs, xml.Attr{Name: xml.Name{Local: "xml:space"}, Value: value})
	}
}

func mergeTemplateStyles(parts map[string][]byte, generated docxStyles) error {
	generatedData, err := marshalOOXML(generated)
	if err != nil {
		return err
	}
	generatedRoot, err := parseXMLNode(generatedData)
	if err != nil {
		return err
	}
	currentData, exists := parts["word/styles.xml"]
	if !exists {
		parts["word/styles.xml"] = generatedData
		return nil
	}
	current, err := parseXMLNode(currentData)
	if err != nil {
		return fmt.Errorf("%w: styles.xml 无效: %v", ErrTemplateInvalid, err)
	}
	ids := make(map[string]struct{})
	for _, style := range current.Children {
		if style.is("style") {
			ids[style.attribute("styleId")] = struct{}{}
		}
	}
	var missing []*xmlNode
	var missingDefaults *xmlNode
	for _, style := range generatedRoot.Children {
		if !style.is("style") {
			if style.is("docDefaults") && current.direct("docDefaults") == nil {
				missingDefaults = style
			}
			continue
		}
		if _, exists := ids[style.attribute("styleId")]; !exists {
			missing = append(missing, style)
		}
	}
	if missingDefaults != nil {
		current.Children = append([]*xmlNode{missingDefaults}, current.Children...)
	}
	if len(missing) == 0 {
		if missingDefaults == nil {
			return nil
		}
	} else {
		insertXMLChildrenBefore(current, "extLst", missing...)
	}
	encoded, err := encodeXMLNode(current)
	if err != nil {
		return err
	}
	parts["word/styles.xml"] = encoded
	return nil
}

func templateNumberingOffsets(parts map[string][]byte) (int, int, error) {
	data, exists := parts["word/numbering.xml"]
	if !exists {
		return 0, 0, nil
	}
	var numbering docxNumbering
	if err := xml.Unmarshal(data, &numbering); err != nil {
		return 0, 0, fmt.Errorf("%w: numbering.xml 无效: %v", ErrTemplateInvalid, err)
	}
	maxAbstract, maxInstance := -1, -1
	for _, abstract := range numbering.Abstracts {
		if abstract.ID > maxAbstract {
			maxAbstract = abstract.ID
		}
	}
	for _, instance := range numbering.Instances {
		if instance.ID > maxInstance {
			maxInstance = instance.ID
		}
	}
	return maxAbstract + 100, maxInstance + 100, nil
}

func mergeTemplateNumbering(parts map[string][]byte, generated docxNumbering) error {
	if len(generated.Abstracts) == 0 && len(generated.Instances) == 0 {
		return nil
	}
	generatedData, err := marshalOOXML(generated)
	if err != nil {
		return err
	}
	currentData, exists := parts["word/numbering.xml"]
	if !exists {
		parts["word/numbering.xml"] = generatedData
		return nil
	}
	generatedRoot, err := parseXMLNode(generatedData)
	if err != nil {
		return err
	}
	current, err := parseXMLNode(currentData)
	if err != nil {
		return fmt.Errorf("%w: numbering.xml 无效: %v", ErrTemplateInvalid, err)
	}
	var abstracts, instances []*xmlNode
	for _, child := range generatedRoot.Children {
		if child.is("abstractNum") {
			abstracts = append(abstracts, child)
		} else if child.is("num") {
			instances = append(instances, child)
		}
	}
	if len(abstracts) > 0 {
		insertXMLChildrenBefore(current, "num", abstracts...)
	}
	if len(instances) > 0 {
		index := len(current.Children)
		for i, child := range current.Children {
			if child.is("numIdMacAtCleanup") || child.is("extLst") {
				index = i
				break
			}
		}
		children := make([]*xmlNode, 0, len(current.Children)+len(instances))
		children = append(children, current.Children[:index]...)
		children = append(children, instances...)
		children = append(children, current.Children[index:]...)
		current.Children = children
	}
	encoded, err := encodeXMLNode(current)
	if err != nil {
		return err
	}
	parts["word/numbering.xml"] = encoded
	return nil
}

func addDOCXRelationship(parts map[string][]byte, source string, relationship docxRelationship) (string, error) {
	return addDOCXRelationshipMode(parts, source, relationship, true)
}

func addDOCXRelationshipUnique(parts map[string][]byte, source string, relationship docxRelationship) (string, error) {
	return addDOCXRelationshipMode(parts, source, relationship, false)
}

func addDOCXRelationshipMode(parts map[string][]byte, source string, relationship docxRelationship, deduplicate bool) (string, error) {
	relsName := relationshipPartPath(source)
	var relationships docxRelationships
	if data, exists := parts[relsName]; exists {
		if err := xml.Unmarshal(data, &relationships); err != nil {
			return "", fmt.Errorf("关系部件 %s 无效: %w", relsName, err)
		}
	}
	maxID := 0
	for _, existing := range relationships.Relationships {
		if deduplicate && existing.Type == relationship.Type && existing.Target == relationship.Target && existing.Mode == relationship.Mode {
			return existing.ID, nil
		}
		if strings.HasPrefix(existing.ID, "rId") {
			if value, err := strconv.Atoi(strings.TrimPrefix(existing.ID, "rId")); err == nil && value > maxID {
				maxID = value
			}
		}
	}
	if relationship.ID == "" {
		relationship.ID = fmt.Sprintf("rId%d", maxID+1)
	}
	for {
		unique := true
		for _, existing := range relationships.Relationships {
			if existing.ID == relationship.ID {
				unique = false
				break
			}
		}
		if unique {
			break
		}
		maxID++
		relationship.ID = fmt.Sprintf("rId%d", maxID+1)
	}
	relationships.XMLName = xml.Name{Space: docxPackageRelNS, Local: "Relationships"}
	relationships.Relationships = append(relationships.Relationships, relationship)
	data, err := marshalOOXML(relationships)
	if err != nil {
		return "", err
	}
	parts[relsName] = data
	return relationship.ID, nil
}

func ensureDOCXContentTypes(parts map[string][]byte) error {
	contentTypes := docxContentTypes{Defaults: []docxContentTypeDefault{
		{Extension: "rels", ContentType: "application/vnd.openxmlformats-package.relationships+xml"},
		{Extension: "xml", ContentType: "application/xml"},
		{Extension: "png", ContentType: "image/png"},
		{Extension: "jpeg", ContentType: "image/jpeg"},
		{Extension: "jpg", ContentType: "image/jpeg"},
	}}
	if data, exists := parts["[Content_Types].xml"]; exists {
		if err := xml.Unmarshal(data, &contentTypes); err != nil {
			return fmt.Errorf("[Content_Types].xml 无效: %w", err)
		}
	}
	defaults := make(map[string]string)
	var defaultList []docxContentTypeDefault
	for _, item := range contentTypes.Defaults {
		key := strings.ToLower(item.Extension)
		if _, exists := defaults[key]; exists {
			continue
		}
		defaults[key] = item.ContentType
		defaultList = append(defaultList, item)
	}
	for _, fallback := range []docxContentTypeDefault{
		{Extension: "rels", ContentType: "application/vnd.openxmlformats-package.relationships+xml"},
		{Extension: "xml", ContentType: "application/xml"},
		{Extension: "png", ContentType: "image/png"},
		{Extension: "jpeg", ContentType: "image/jpeg"},
		{Extension: "jpg", ContentType: "image/jpeg"},
		{Extension: "emf", ContentType: "image/x-emf"},
		{Extension: "wmf", ContentType: "image/x-wmf"},
	} {
		if _, exists := defaults[fallback.Extension]; !exists {
			defaults[fallback.Extension] = fallback.ContentType
			defaultList = append(defaultList, fallback)
		}
	}
	overrides := make(map[string]string)
	var overrideList []docxContentTypeOverride
	for _, item := range contentTypes.Overrides {
		if _, exists := parts[strings.TrimPrefix(item.PartName, "/")]; !exists {
			continue
		}
		if _, exists := overrides[item.PartName]; exists {
			continue
		}
		overrides[item.PartName] = item.ContentType
		overrideList = append(overrideList, item)
	}
	names := make([]string, 0, len(parts))
	for name := range parts {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if name == "[Content_Types].xml" {
			continue
		}
		if _, exists := overrides["/"+name]; exists {
			continue
		}
		extension := strings.ToLower(strings.TrimPrefix(path.Ext(name), "."))
		if _, exists := defaults[extension]; exists {
			continue
		}
		if contentType, ok := standardDOCXOverride(name); ok {
			item := docxContentTypeOverride{PartName: "/" + name, ContentType: contentType}
			overrides[item.PartName] = item.ContentType
			overrideList = append(overrideList, item)
			continue
		}
		return fmt.Errorf("模板部件 %s 缺少内容类型", name)
	}
	// 主文档及 Word 部件显式声明 Override，提升 Word/WPS 对精简包的兼容性。
	for _, name := range names {
		if _, exists := overrides["/"+name]; exists {
			continue
		}
		if contentType, ok := standardDOCXOverride(name); ok {
			item := docxContentTypeOverride{PartName: "/" + name, ContentType: contentType}
			overrides[item.PartName] = item.ContentType
			overrideList = append(overrideList, item)
		}
	}
	sort.Slice(overrideList, func(i, j int) bool { return overrideList[i].PartName < overrideList[j].PartName })
	contentTypes.XMLName = xml.Name{Space: docxContentTypesNS, Local: "Types"}
	contentTypes.Defaults = defaultList
	contentTypes.Overrides = overrideList
	data, err := marshalOOXML(contentTypes)
	if err != nil {
		return err
	}
	parts["[Content_Types].xml"] = data
	return nil
}

func standardDOCXOverride(name string) (string, bool) {
	switch name {
	case "word/document.xml":
		return "application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml", true
	case "word/styles.xml":
		return "application/vnd.openxmlformats-officedocument.wordprocessingml.styles+xml", true
	case "word/numbering.xml":
		return "application/vnd.openxmlformats-officedocument.wordprocessingml.numbering+xml", true
	case "word/settings.xml":
		return "application/vnd.openxmlformats-officedocument.wordprocessingml.settings+xml", true
	case "word/fontTable.xml":
		return "application/vnd.openxmlformats-officedocument.wordprocessingml.fontTable+xml", true
	case "word/webSettings.xml":
		return "application/vnd.openxmlformats-officedocument.wordprocessingml.webSettings+xml", true
	case "docProps/core.xml":
		return "application/vnd.openxmlformats-package.core-properties+xml", true
	case "docProps/app.xml":
		return "application/vnd.openxmlformats-officedocument.extended-properties+xml", true
	}
	if isTemplateHeaderFooter(name) {
		if strings.HasPrefix(strings.ToLower(path.Base(name)), "footer") {
			return "application/vnd.openxmlformats-officedocument.wordprocessingml.footer+xml", true
		}
		return "application/vnd.openxmlformats-officedocument.wordprocessingml.header+xml", true
	}
	return "", false
}

func maxTemplateDrawingAndImageIDs(parts map[string][]byte) (int, int, error) {
	maxDrawing, maxImage := 0, 0
	for name, data := range parts {
		if isDOCXXMLPart(name) {
			decoder := xml.NewDecoder(bytes.NewReader(data))
			decoder.Strict = true
			for {
				token, err := decoder.Token()
				if errors.Is(err, io.EOF) {
					break
				}
				if err != nil {
					return 0, 0, err
				}
				if start, ok := token.(xml.StartElement); ok && start.Name.Space == docxDrawingNS && start.Name.Local == "docPr" {
					for _, attr := range start.Attr {
						if attr.Name.Local == "id" {
							value, _ := strconv.Atoi(attr.Value)
							if value > maxDrawing {
								maxDrawing = value
							}
						}
					}
				}
			}
		}
		if strings.HasPrefix(name, "word/media/image") {
			base := strings.TrimSuffix(path.Base(name), path.Ext(name))
			value, _ := strconv.Atoi(strings.TrimPrefix(base, "image"))
			if value > maxImage {
				maxImage = value
			}
		}
	}
	return maxDrawing, maxImage, nil
}
