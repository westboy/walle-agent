package docgen

// Theme 描述内置排版主题；只写字体名称，不携带字体文件。
type Theme struct {
	Name         string
	BodyFont     string
	EastAsiaFont string
	HeadingFont  string
	MonoFont     string
	BodySizeHalf int
	HeadingColor string
	TableHeader  string
	TableStripe  string
	LineSpacing  int
	Compact      bool
}

func builtinTheme(name string) (Theme, bool) {
	switch name {
	case "", "default":
		return Theme{
			Name: "default", BodyFont: "Calibri", EastAsiaFont: "微软雅黑", HeadingFont: "Calibri",
			MonoFont: "Consolas", BodySizeHalf: 21, HeadingColor: "1F2937", TableHeader: "EEF2F7",
			TableStripe: "F8FAFC", LineSpacing: 320,
		}, true
	case "report-cn":
		return Theme{
			Name: "report-cn", BodyFont: "Calibri", EastAsiaFont: "宋体", HeadingFont: "微软雅黑",
			MonoFont: "Consolas", BodySizeHalf: 21, HeadingColor: "111827", TableHeader: "E5E7EB",
			TableStripe: "F9FAFB", LineSpacing: 360,
		}, true
	case "compact":
		return Theme{
			Name: "compact", BodyFont: "Calibri", EastAsiaFont: "微软雅黑", HeadingFont: "Calibri",
			MonoFont: "Consolas", BodySizeHalf: 19, HeadingColor: "1F2937", TableHeader: "EEF2F7",
			TableStripe: "F8FAFC", LineSpacing: 260, Compact: true,
		}, true
	default:
		return Theme{}, false
	}
}

func isBuiltinTemplate(name string) bool {
	_, ok := builtinTheme(name)
	return ok
}
