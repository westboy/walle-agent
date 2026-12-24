package docgen

const (
	MaxInlineJSONBytes    = 256 << 10
	MaxBlocks             = 2000
	MaxTableRows          = 2000
	MaxTableCells         = 50000
	MaxTableColumns       = 30
	MaxInlineCells        = 100000
	MaxCSVFileBytes       = 20 << 20
	MaxCSVRows            = 200000
	MaxCSVTotalBytes      = 64 << 20
	MaxCSVTotalRows       = 1000000
	MaxCSVTotalCells      = 5000000
	MaxTemplateBytes      = 20 << 20
	MaxTemplateUnpacked   = 80 << 20
	MaxTemplateEntryBytes = 20 << 20
	MaxTemplateEntries    = 2000
	MaxImageBytes         = 10 << 20
	MaxImagePixels        = 20000000
	MaxImages             = 40
	MaxImageTotalBytes    = 40 << 20
	MaxImageTotalPixels   = 200000000
	MaxOutputBytes        = 150 << 20
	MaxCellTextUnits      = 32767
	MaxFormulaUnits       = 8192
	MaxSheets             = 50
	MaxColumns            = 100
	// maxChartValueSpan/maxChartValueMagnitude 给 ReportLab 脚本的边距扩大
	// 与像素缩放乘法留出头 room，避免中间结果溢出为 Inf。
	maxChartValueSpan      = 1e300
	maxChartValueMagnitude = 1e300
)
