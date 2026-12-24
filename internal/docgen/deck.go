package docgen

import (
	"bytes"
	"fmt"
	"path"
	"sort"
	"strings"
	"unicode/utf8"
)

const (
	maxDeckSlides       = 100
	maxDeckTitleUnits   = 300
	maxDeckTextUnits    = 8000
	maxDeckPlaceholders = 5
	maxDeckRuns         = 100
)

// DeckIR 是独立于 DocumentIR 的演示文稿中间表示，不承载文档块或工作区目标路径。
type DeckIR struct {
	SchemaVersion int         `json:"schemaVersion"`
	Size          string      `json:"size"`
	Theme         string      `json:"theme,omitempty"`
	Slides        []DeckSlide `json:"slides"`
}

// DeckSlide 描述一页幻灯片；Title/Subtitle 用于标题区域，正文区域通过 Placeholders 提供。
type DeckSlide struct {
	Layout       string                     `json:"layout"`
	Title        string                     `json:"title,omitempty"`
	Subtitle     string                     `json:"subtitle,omitempty"`
	Placeholders map[string]DeckPlaceholder `json:"placeholders,omitempty"`
}

// DeckPlaceholder 的 text、runs、imagePath 三选一；runs 仅支持粗体、斜体与下划线。
type DeckPlaceholder struct {
	Text      string      `json:"text,omitempty"`
	Runs      []InlineRun `json:"runs,omitempty"`
	ImagePath string      `json:"imagePath,omitempty"`
}

// decodeDeck 严格解析 deck JSON，拒绝未知字段与尾随值，避免静默忽略模型输入。
func decodeDeck(data []byte) (*DeckIR, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, &ValidationError{Issues: []Issue{{Path: "deck", Code: "invalid_type", Message: "deck 必须是 JSON 对象"}}}
	}
	var deck DeckIR
	if err := decodeStrict(data, &deck, false); err != nil {
		return nil, err
	}
	return &deck, nil
}

// ValidateDeck 做无副作用的 DeckIR 校验，问题路径与 document_render 的 deck JSON 一致。
func ValidateDeck(deck *DeckIR) []Issue {
	if deck == nil {
		return []Issue{{Path: "deck", Code: "invalid_type", Message: "deck 必须是对象"}}
	}
	var issues []Issue
	add := func(issuePath, code, message string) {
		issues = append(issues, Issue{Path: issuePath, Code: code, Message: message})
	}
	if deck.SchemaVersion != 1 {
		add("deck.schemaVersion", "unsupported", "schemaVersion 只支持 1")
	}
	if deck.Size != "16:9" && deck.Size != "4:3" {
		add("deck.size", "invalid_value", "size 只支持 16:9 或 4:3")
	}
	if deck.Theme != "" && deck.Theme != "default" && deck.Theme != "party-history" {
		add("deck.theme", "invalid_value", "theme 只支持 default 或 party-history")
	}
	if len(deck.Slides) < 1 || len(deck.Slides) > maxDeckSlides {
		add("deck.slides", "out_of_range", fmt.Sprintf("slides 数量必须在 1–%d 之间", maxDeckSlides))
	}
	for slideIndex, slide := range deck.Slides {
		base := fmt.Sprintf("deck.slides[%d]", slideIndex)
		allowed, layoutOK := deckPlaceholderKeys(slide.Layout)
		if !layoutOK {
			add(base+".layout", "invalid_value", "layout 只支持 title/title_content/two_column/section/blank")
		}
		validateDeckText(slide.Title, base+".title", maxDeckTitleUnits, add)
		validateDeckText(slide.Subtitle, base+".subtitle", maxDeckTextUnits, add)
		if slide.Layout == "blank" && slide.Title != "" {
			if _, exists := slide.Placeholders["title"]; exists {
				add(base+".placeholders.title", "invalid_value", "blank 布局的 title 占位符与 slide.title 只能二选一")
			}
		}
		if slide.Layout == "blank" && slide.Subtitle != "" {
			if _, exists := slide.Placeholders["subtitle"]; exists {
				add(base+".placeholders.subtitle", "invalid_value", "blank 布局的 subtitle 占位符与 slide.subtitle 只能二选一")
			}
		}
		if len(slide.Placeholders) > maxDeckPlaceholders {
			add(base+".placeholders", "too_large", fmt.Sprintf("占位符最多 %d 个", maxDeckPlaceholders))
		}
		keys := make([]string, 0, len(slide.Placeholders))
		for key := range slide.Placeholders {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			placeholder := slide.Placeholders[key]
			placeholderPath := base + ".placeholders." + key
			if _, ok := allowed[key]; !ok {
				add(placeholderPath, "unsupported", deckPlaceholderKeyMessage(slide.Layout))
			}
			forms := 0
			if placeholder.Text != "" {
				forms++
			}
			if len(placeholder.Runs) > 0 {
				forms++
			}
			if placeholder.ImagePath != "" {
				forms++
			}
			if forms == 0 {
				add(placeholderPath, "missing_field", "text、runs、imagePath 必须提供一个")
			}
			if forms > 1 {
				add(placeholderPath, "invalid_value", "text、runs、imagePath 只能二选一")
			}
			validateDeckText(placeholder.Text, placeholderPath+".text", maxDeckTextUnits, add)
			if len(placeholder.Runs) > maxDeckRuns {
				add(placeholderPath+".runs", "too_large", fmt.Sprintf("单个占位符最多 %d 个 runs", maxDeckRuns))
			}
			validateRuns(placeholder.Runs, placeholderPath+".runs", add)
			runUnits := 0
			for runIndex, run := range placeholder.Runs {
				validateDeckText(run.Text, fmt.Sprintf("%s.runs[%d].text", placeholderPath, runIndex), maxDeckTextUnits, add)
				runUnits += utf16Units(run.Text)
				if run.Strike || run.Code || run.Color != "" || run.Link != "" {
					add(fmt.Sprintf("%s.runs[%d]", placeholderPath, runIndex), "unsupported", "PPTX runs 只支持 text、bold、italic、underline")
				}
			}
			if runUnits > maxDeckTextUnits {
				add(placeholderPath+".runs", "too_large", fmt.Sprintf("runs 总文本不能超过 %d 个 UTF-16 单元", maxDeckTextUnits))
			}
			if placeholder.ImagePath != "" {
				if err := validateRelativeAssetPath(placeholder.ImagePath); err != nil {
					add(placeholderPath+".imagePath", "invalid_path", "图片路径必须是工作区内相对路径，不支持 URL、绝对路径或反斜杠")
				} else if !oneOf(strings.ToLower(path.Ext(placeholder.ImagePath)), ".png", ".jpg", ".jpeg") {
					add(placeholderPath+".imagePath", "unsupported", "图片扩展名只支持 .png/.jpg/.jpeg")
				}
			}
		}
	}
	return issues
}

func deckPlaceholderKeys(layout string) (map[string]struct{}, bool) {
	switch layout {
	case "title", "title_content", "section":
		return map[string]struct{}{"body": {}, "image": {}}, true
	case "two_column":
		return map[string]struct{}{"left": {}, "right": {}, "image": {}}, true
	case "blank":
		return map[string]struct{}{"title": {}, "subtitle": {}, "body": {}, "left": {}, "right": {}, "image": {}}, true
	default:
		return nil, false
	}
}

func deckPlaceholderKeyMessage(layout string) string {
	switch layout {
	case "title", "title_content", "section":
		return "该布局的占位符键只支持 body/image；标题与副标题请使用 slide.title/subtitle"
	case "two_column":
		return "该布局的占位符键只支持 left/right/image；标题与副标题请使用 slide.title/subtitle"
	case "blank":
		return "blank 布局的占位符键只支持 title/subtitle/body/left/right/image"
	default:
		return "占位符键不受支持"
	}
}

func validateDeckText(value, issuePath string, maximum int, add func(string, string, string)) {
	if value == "" {
		return
	}
	if !utf8.ValidString(value) {
		add(issuePath, "invalid_value", "文本必须是有效 UTF-8")
	}
	if utf16Units(value) > maximum {
		add(issuePath, "too_large", fmt.Sprintf("文本不能超过 %d 个 UTF-16 单元", maximum))
	}
	if strings.ContainsRune(value, '\x00') {
		add(issuePath, "invalid_value", "文本不能包含空字符")
	}
}

// deckImageRefs 提取按路径排序的图片引用，供资产校验与隔离目录写入共用同一顺序。
func deckImageRefs(deck *DeckIR) []string {
	if deck == nil {
		return nil
	}
	seen := make(map[string]struct{})
	var refs []string
	for _, slide := range deck.Slides {
		for _, placeholder := range slide.Placeholders {
			if placeholder.ImagePath == "" {
				continue
			}
			key := normalizeAssetPath(placeholder.ImagePath)
			if _, exists := seen[key]; exists {
				continue
			}
			seen[key] = struct{}{}
			refs = append(refs, key)
		}
	}
	sort.Strings(refs)
	return refs
}
