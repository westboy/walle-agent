package docgen

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDeckValidateAcceptsSupportedLayouts(t *testing.T) {
	deck := &DeckIR{
		SchemaVersion: 1,
		Size:          "16:9",
		Theme:         "party-history",
		Slides: []DeckSlide{
			{Layout: "title", Title: "标题", Subtitle: "副标题", Placeholders: map[string]DeckPlaceholder{"body": {Text: "正文"}}},
			{Layout: "title_content", Title: "标题", Placeholders: map[string]DeckPlaceholder{"body": {Runs: []InlineRun{{Text: "粗体", Bold: true}, {Text: "斜体", Italic: true}, {Text: "下划线", Underline: true}}}}},
			{Layout: "two_column", Placeholders: map[string]DeckPlaceholder{"left": {Text: "左"}, "right": {Text: "右"}}},
			{Layout: "section", Title: "章节", Subtitle: "说明"},
			{Layout: "blank", Placeholders: map[string]DeckPlaceholder{"title": {Text: "自由标题"}, "subtitle": {Text: "说明"}, "image": {ImagePath: "images/chart.png"}}},
		},
	}
	if issues := ValidateDeck(deck); len(issues) != 0 {
		t.Fatalf("ValidateDeck = %+v, want no issues", issues)
	}
}

func TestDeckValidateRejectsInvalidEnvelope(t *testing.T) {
	for _, test := range []struct {
		name string
		deck *DeckIR
		path string
	}{
		{name: "nil", deck: nil, path: "deck"},
		{name: "schema", deck: &DeckIR{SchemaVersion: 2, Size: "16:9", Slides: []DeckSlide{{Layout: "blank"}}}, path: "deck.schemaVersion"},
		{name: "size", deck: &DeckIR{SchemaVersion: 1, Size: "wide", Slides: []DeckSlide{{Layout: "blank"}}}, path: "deck.size"},
		{name: "theme", deck: &DeckIR{SchemaVersion: 1, Size: "16:9", Theme: "neon", Slides: []DeckSlide{{Layout: "blank"}}}, path: "deck.theme"},
		{name: "no slides", deck: &DeckIR{SchemaVersion: 1, Size: "16:9"}, path: "deck.slides"},
		{name: "too many slides", deck: &DeckIR{SchemaVersion: 1, Size: "16:9", Slides: make([]DeckSlide, 101)}, path: "deck.slides"},
		{name: "layout", deck: &DeckIR{SchemaVersion: 1, Size: "4:3", Slides: []DeckSlide{{Layout: "chart"}}}, path: "deck.slides[0].layout"},
	} {
		t.Run(test.name, func(t *testing.T) {
			issues := ValidateDeck(test.deck)
			if !hasIssuePath(issues, test.path) {
				t.Fatalf("issues = %+v, want path %s", issues, test.path)
			}
		})
	}
}

func TestDeckValidateRejectsInvalidPlaceholders(t *testing.T) {
	for _, test := range []struct {
		name        string
		layout      string
		placeholder DeckPlaceholder
		wantPath    string
	}{
		{name: "layout key", layout: "title", placeholder: DeckPlaceholder{Text: "x"}, wantPath: "deck.slides[0].placeholders.left"},
		{name: "title content key", layout: "title_content", placeholder: DeckPlaceholder{Text: "x"}, wantPath: "deck.slides[0].placeholders.subtitle"},
		{name: "empty", layout: "blank", placeholder: DeckPlaceholder{}, wantPath: "deck.slides[0].placeholders.body"},
		{name: "text and runs", layout: "blank", placeholder: DeckPlaceholder{Text: "x", Runs: []InlineRun{{Text: "y"}}}, wantPath: "deck.slides[0].placeholders.body"},
		{name: "text and image", layout: "blank", placeholder: DeckPlaceholder{Text: "x", ImagePath: "a.png"}, wantPath: "deck.slides[0].placeholders.body"},
		{name: "runs and image", layout: "blank", placeholder: DeckPlaceholder{Runs: []InlineRun{{Text: "x"}}, ImagePath: "a.png"}, wantPath: "deck.slides[0].placeholders.body"},
		{name: "empty run", layout: "blank", placeholder: DeckPlaceholder{Runs: []InlineRun{{}}}, wantPath: "deck.slides[0].placeholders.body.runs[0].text"},
		{name: "unsupported run style", layout: "blank", placeholder: DeckPlaceholder{Runs: []InlineRun{{Text: "x", Strike: true}}}, wantPath: "deck.slides[0].placeholders.body.runs[0]"},
		{name: "invalid utf8", layout: "blank", placeholder: DeckPlaceholder{Text: string([]byte{0xff})}, wantPath: "deck.slides[0].placeholders.body.text"},
		{name: "nul text", layout: "blank", placeholder: DeckPlaceholder{Text: "a\x00b"}, wantPath: "deck.slides[0].placeholders.body.text"},
		{name: "long text", layout: "blank", placeholder: DeckPlaceholder{Text: strings.Repeat("x", maxDeckTextUnits+1)}, wantPath: "deck.slides[0].placeholders.body.text"},
		{name: "nul run", layout: "blank", placeholder: DeckPlaceholder{Runs: []InlineRun{{Text: "a\x00b"}}}, wantPath: "deck.slides[0].placeholders.body.runs[0].text"},
		{name: "long runs", layout: "blank", placeholder: DeckPlaceholder{Runs: []InlineRun{{Text: strings.Repeat("x", maxDeckTextUnits/2)}, {Text: strings.Repeat("y", maxDeckTextUnits/2+1)}}}, wantPath: "deck.slides[0].placeholders.body.runs"},
	} {
		t.Run(test.name, func(t *testing.T) {
			deck := &DeckIR{SchemaVersion: 1, Size: "16:9", Slides: []DeckSlide{{Layout: test.layout, Placeholders: map[string]DeckPlaceholder{"body": test.placeholder}}}}
			if test.name == "layout key" {
				deck.Slides[0].Placeholders = map[string]DeckPlaceholder{"left": test.placeholder}
			}
			if test.name == "title content key" {
				deck.Slides[0].Placeholders = map[string]DeckPlaceholder{"subtitle": test.placeholder}
			}
			if issues := ValidateDeck(deck); !hasIssuePath(issues, test.wantPath) {
				t.Fatalf("issues = %+v, want path %s", issues, test.wantPath)
			}
		})
	}
}

func TestDeckValidateRejectsBlankTopLevelAndPlaceholderConflicts(t *testing.T) {
	base := func() *DeckIR {
		return &DeckIR{SchemaVersion: 1, Size: "16:9", Slides: []DeckSlide{{Layout: "blank"}}}
	}
	for _, test := range []struct {
		name      string
		mutate    func(*DeckIR)
		wantPaths []string
	}{
		{name: "title", mutate: func(deck *DeckIR) {
			deck.Slides[0].Title = "顶层标题"
			deck.Slides[0].Placeholders = map[string]DeckPlaceholder{"title": {Text: "占位符标题"}}
		}, wantPaths: []string{"deck.slides[0].placeholders.title"}},
		{name: "subtitle", mutate: func(deck *DeckIR) {
			deck.Slides[0].Subtitle = "顶层副标题"
			deck.Slides[0].Placeholders = map[string]DeckPlaceholder{"subtitle": {Text: "占位符副标题"}}
		}, wantPaths: []string{"deck.slides[0].placeholders.subtitle"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			deck := base()
			test.mutate(deck)
			issues := ValidateDeck(deck)
			for _, path := range test.wantPaths {
				if !hasIssuePath(issues, path) {
					t.Fatalf("issues = %+v, want path %s", issues, path)
				}
			}
		})
	}
}

func TestDeckValidateRejectsUnsafeImagePaths(t *testing.T) {
	for _, imagePath := range []string{"/tmp/a.png", `C:\a.png`, "../a.png", "images/../../a.png", `images\a.png`, "https://example.com/a.png", "a.gif", "a.png\x00"} {
		t.Run(imagePath, func(t *testing.T) {
			deck := &DeckIR{SchemaVersion: 1, Size: "16:9", Slides: []DeckSlide{{Layout: "blank", Placeholders: map[string]DeckPlaceholder{"image": {ImagePath: imagePath}}}}}
			if issues := ValidateDeck(deck); !hasIssuePath(issues, "deck.slides[0].placeholders.image.imagePath") {
				t.Fatalf("image path %q issues = %+v", imagePath, issues)
			}
		})
	}
}

func TestDeckDecodeIsStrictAndUsesDocumentedJSONNames(t *testing.T) {
	raw := []byte(`{"schemaVersion":1,"size":"4:3","theme":"party-history","slides":[{"layout":"title_content","title":"标题","subtitle":"副标题","placeholders":{"body":{"runs":[{"text":"重点","bold":true,"italic":true,"underline":true}]}}}]}`)
	deck, err := decodeDeck(raw)
	if err != nil {
		t.Fatalf("decodeDeck: %v", err)
	}
	if issues := ValidateDeck(deck); len(issues) != 0 {
		t.Fatalf("decoded deck invalid: %+v", issues)
	}
	encoded, err := json.Marshal(deck)
	if err != nil {
		t.Fatalf("marshal deck: %v", err)
	}
	for _, field := range []string{`"schemaVersion"`, `"size"`, `"theme"`, `"slides"`, `"layout"`, `"title"`, `"subtitle"`, `"placeholders"`, `"runs"`, `"bold"`, `"italic"`, `"underline"`} {
		if !strings.Contains(string(encoded), field) {
			t.Fatalf("encoded deck missing JSON field %s: %s", field, encoded)
		}
	}
	for _, invalid := range [][]byte{
		[]byte(`{"schemaVersion":1,"size":"16:9","slides":[],"unknown":true}`),
		[]byte(`{"schemaVersion":1,"size":"16:9","slides":[]} {}`),
		[]byte(`{"schemaVersion":1,"size":"16:9","slides":[],}`),
		[]byte(`null`),
	} {
		if _, err := decodeDeck(invalid); err == nil {
			t.Fatalf("decodeDeck(%s) should fail", invalid)
		}
	}
}

func TestDeckImageRefsAreNormalizedAndUnique(t *testing.T) {
	deck := &DeckIR{Slides: []DeckSlide{
		{Layout: "blank", Placeholders: map[string]DeckPlaceholder{"image": {ImagePath: "images/../images/a.png"}, "body": {Text: "x"}}},
		{Layout: "blank", Placeholders: map[string]DeckPlaceholder{"image": {ImagePath: "b.jpg"}}},
		{Layout: "blank", Placeholders: map[string]DeckPlaceholder{"left": {ImagePath: "images/a.png"}}},
	}}
	refs := deckImageRefs(deck)
	if len(refs) != 2 || refs[0] != "b.jpg" || refs[1] != "images/a.png" {
		t.Fatalf("refs = %#v", refs)
	}
}

func hasIssuePath(issues []Issue, want string) bool {
	for _, issue := range issues {
		if issue.Path == want {
			return true
		}
	}
	return false
}
