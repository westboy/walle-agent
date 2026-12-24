package docgen

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"
)

// 采用 dataviz 参考主题中已通过相邻色 CVD 校验的固定顺序；不按排名重新着色。
var docxChartColors = []color.RGBA{
	{R: 0x25, G: 0x7d, B: 0xe0, A: 0xff},
	{R: 0xf4, G: 0x72, B: 0x30, A: 0xff},
	{R: 0x00, G: 0xb8, B: 0x94, A: 0xff},
	{R: 0xf2, G: 0xa6, B: 0x00, A: 0xff},
	{R: 0xee, G: 0x7f, B: 0xac, A: 0xff},
	{R: 0x00, G: 0x8a, B: 0x17, A: 0xff},
	{R: 0x6a, G: 0x4c, B: 0xe2, A: 0xff},
	{R: 0xec, G: 0x46, B: 0x47, A: 0xff},
}

var (
	docxChartInk       = color.RGBA{R: 0x19, G: 0x19, B: 0x19, A: 0xff}
	docxChartSecondary = color.RGBA{R: 0x66, G: 0x66, B: 0x66, A: 0xff}
	docxChartGrid      = color.RGBA{R: 0xe5, G: 0xe7, B: 0xeb, A: 0xff}
	docxChartSurface   = color.RGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}
)

func renderChartPNG(spec *ChartSpec) ([]byte, error) {
	if spec == nil {
		return nil, errors.New("图表定义为空")
	}
	canvas := image.NewRGBA(image.Rect(0, 0, 1200, 720))
	draw.Draw(canvas, canvas.Bounds(), &image.Uniform{C: docxChartSurface}, image.Point{}, draw.Src)
	fontFace := basicfont.Face7x13
	drawText := func(x, y int, text string, ink color.RGBA) {
		drawer := &font.Drawer{Dst: canvas, Src: image.NewUniform(ink), Face: fontFace, Dot: fixed.P(x, y)}
		drawer.DrawString(text)
	}
	if isASCIIChartText(spec.Title) && spec.Title != "" {
		drawText(40, 32, spec.Title, docxChartInk)
	}
	// 图例只画色块，系列名称由紧邻 PNG 的数据表承载，避免缺字体产生方框。
	for series := range spec.Series {
		x := 40 + series*150
		if x+24 > 1160 {
			break
		}
		draw.Draw(canvas, image.Rect(x, 48, x+24, 56), &image.Uniform{C: docxChartColors[series]}, image.Point{}, draw.Src)
	}
	switch spec.Kind {
	case "bar":
		drawBarChart(canvas, spec, drawText)
	case "line":
		drawLineChart(canvas, spec, drawText)
	case "pie":
		drawPieChart(canvas, spec, drawText)
	default:
		return nil, fmt.Errorf("不支持的图表类型 %s", spec.Kind)
	}
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, canvas); err != nil {
		return nil, fmt.Errorf("编码图表 PNG: %w", err)
	}
	return buffer.Bytes(), nil
}

type docxChartTextFunc func(x, y int, text string, ink color.RGBA)

func drawBarChart(canvas *image.RGBA, spec *ChartSpec, text docxChartTextFunc) {
	left, right, top, bottom := 90, 40, 90, 590
	plot := image.Rect(left, top, 1200-right, bottom)
	scale := chartMagnitude(spec)
	min, max := chartRange(spec)
	zero := chartValueY(0, min, max, plot)
	for tick := 0; tick <= 4; tick++ {
		scaledValue := min + (max-min)*float64(tick)/4
		y := chartValueY(scaledValue, min, max, plot)
		draw.Draw(canvas, image.Rect(plot.Min.X, y, plot.Max.X, y+1), &image.Uniform{C: docxChartGrid}, image.Point{}, draw.Src)
		labelX := left - 10
		label := formatChartTick(scaledValue * scale)
		text(labelX-len(label)*7, y+9, label, docxChartSecondary)
	}
	draw.Draw(canvas, image.Rect(plot.Min.X, zero, plot.Max.X, zero+1), &image.Uniform{C: docxChartSecondary}, image.Point{}, draw.Src)
	categories := len(spec.Categories)
	if categories == 0 {
		return
	}
	band := float64(plot.Dx()) / float64(categories)
	seriesCount := len(spec.Series)
	for category := 0; category < categories; category++ {
		usable := band - 8
		gap := 2.0
		if usable-float64(seriesCount-1)*gap < float64(seriesCount) {
			gap = 0
		}
		width := (usable - float64(seriesCount-1)*gap) / float64(seriesCount)
		if width > 24 {
			width = 24
		}
		if width < 1 {
			width = 1
		}
		groupWidth := float64(seriesCount)*width + float64(seriesCount-1)*gap
		start := float64(plot.Min.X) + float64(category)*band + (band-groupWidth)/2
		for series := 0; series < seriesCount; series++ {
			value := spec.Series[series].Values[category]
			y := chartValueY(value/scale, min, max, plot)
			x0 := int(math.Round(start + float64(series)*(width+gap)))
			x1 := int(math.Round(float64(x0) + width))
			if x1 <= x0 {
				x1 = x0 + 1
			}
			y0, y1 := y, zero
			if y0 > y1 {
				y0, y1 = y1, y0
			}
			rect := image.Rect(x0, y0, x1, y1)
			draw.Draw(canvas, rect, &image.Uniform{C: docxChartColors[series]}, image.Point{}, draw.Src)
		}
		label := strconv.Itoa(category + 1)
		text(plot.Min.X+int(float64(category)*band+band/2)-3, bottom+24, label, docxChartSecondary)
	}
}

func drawLineChart(canvas *image.RGBA, spec *ChartSpec, text docxChartTextFunc) {
	left, right, top, bottom := 90, 70, 90, 590
	plot := image.Rect(left, top, 1200-right, bottom)
	scale := chartMagnitude(spec)
	min, max := chartRange(spec)
	for tick := 0; tick <= 4; tick++ {
		scaledValue := min + (max-min)*float64(tick)/4
		y := chartValueY(scaledValue, min, max, plot)
		draw.Draw(canvas, image.Rect(plot.Min.X, y, plot.Max.X, y+1), &image.Uniform{C: docxChartGrid}, image.Point{}, draw.Src)
		label := formatChartTick(scaledValue * scale)
		text(left-10-len(label)*7, y+9, label, docxChartSecondary)
	}
	draw.Draw(canvas, image.Rect(plot.Min.X, chartValueY(0, min, max, plot), plot.Max.X, chartValueY(0, min, max, plot)+1), &image.Uniform{C: docxChartSecondary}, image.Point{}, draw.Src)
	categories := len(spec.Categories)
	if categories == 0 {
		return
	}
	for series, data := range spec.Series {
		var previous image.Point
		for category, value := range data.Values {
			x := plot.Min.X
			if categories > 1 {
				x = plot.Min.X + category*(plot.Dx()-1)/(categories-1)
			} else {
				x = (plot.Min.X + plot.Max.X) / 2
			}
			y := chartValueY(value/scale, min, max, plot)
			point := image.Pt(x, y)
			if category > 0 {
				drawThickLine(canvas, previous, point, docxChartColors[series])
			}
			draw.Draw(canvas, image.Rect(x-5, y-5, x+6, y+6), &image.Uniform{C: docxChartSurface}, image.Point{}, draw.Src)
			draw.Draw(canvas, image.Rect(x-4, y-4, x+5, y+5), &image.Uniform{C: docxChartColors[series]}, image.Point{}, draw.Src)
			previous = point
		}
		label := strconv.Itoa(series + 1)
		text(plot.Max.X+12, plot.Min.Y+series*24+10, label, docxChartSecondary)
	}
	for category := 0; category < categories; category++ {
		x := plot.Min.X
		if categories > 1 {
			x = plot.Min.X + category*(plot.Dx()-1)/(categories-1)
		}
		label := strconv.Itoa(category + 1)
		text(x-3, bottom+24, label, docxChartSecondary)
	}
}

func drawPieChart(canvas *image.RGBA, spec *ChartSpec, text docxChartTextFunc) {
	if len(spec.Series) == 0 {
		text(40, 120, "NO DATA", docxChartSecondary)
		return
	}
	for _, value := range spec.Series[0].Values {
		if value < 0 {
			text(40, 120, "NEGATIVE VALUES NOT SUPPORTED", docxChartSecondary)
			return
		}
	}
	values := make([]float64, min(8, len(spec.Categories)))
	scale := chartSeriesMagnitude(spec.Series[0].Values)
	if scale == 0 {
		scale = 1
	}
	total := 0.0
	for category := range spec.Categories {
		value := spec.Series[0].Values[category] / scale
		if value < 0 {
			value = 0
		}
		if category < 7 {
			values[category] = value
		} else {
			values[7] += value
		}
		total += value
	}
	center := image.Pt(470, 360)
	radius := 235
	if total <= 0 {
		drawCircle(canvas, center, radius, docxChartGrid)
		text(center.X-28, center.Y+4, "0", docxChartSecondary)
		return
	}
	start := -math.Pi / 2
	for index, value := range values {
		if value <= 0 {
			continue
		}
		end := start + 2*math.Pi*value/total
		drawPieSlice(canvas, center, radius, start, end, docxChartColors[index])
		if end-start > 0.18 {
			middle := (start + end) / 2
			x := center.X + int(math.Cos(middle)*float64(radius)*0.68)
			y := center.Y + int(math.Sin(middle)*float64(radius)*0.68)
			text(x-3, y+4, strconv.Itoa(index+1), docxChartInk)
		}
		start = end
	}
	for index := range values {
		x := 840
		y := 170 + index*42
		draw.Draw(canvas, image.Rect(x, y, x+28, y+12), &image.Uniform{C: docxChartColors[index]}, image.Point{}, draw.Src)
		text(x+42, y+11, strconv.Itoa(index+1), docxChartSecondary)
	}
}

func chartMagnitude(spec *ChartSpec) float64 {
	maximum := 0.0
	for _, series := range spec.Series {
		maximum = max(maximum, chartSeriesMagnitude(series.Values))
	}
	if maximum == 0 {
		return 1
	}
	return maximum
}

func chartSeriesMagnitude(values []float64) float64 {
	maximum := 0.0
	for _, value := range values {
		maximum = max(maximum, math.Abs(value))
	}
	return maximum
}

func chartRange(spec *ChartSpec) (float64, float64) {
	scale := chartMagnitude(spec)
	min, max := 0.0, 0.0
	for _, series := range spec.Series {
		for _, value := range series.Values {
			scaled := value / scale
			if scaled < min {
				min = scaled
			}
			if scaled > max {
				max = scaled
			}
		}
	}
	if min == max {
		if max == 0 {
			max = 1
		}
		min -= math.Abs(max) * 0.1
		max += math.Abs(max) * 0.1
	}
	padding := (max - min) * 0.05
	return min - padding, max + padding
}

func chartValueY(value, min, max float64, plot image.Rectangle) int {
	if max == min {
		return (plot.Min.Y + plot.Max.Y) / 2
	}
	ratio := (value - min) / (max - min)
	return plot.Max.Y - int(math.Round(ratio*float64(plot.Dy())))
}

func formatChartTick(value float64) string {
	absolute := math.Abs(value)
	switch {
	case absolute >= 1e15 || (absolute > 0 && absolute < 1e-4):
		return strconv.FormatFloat(value, 'g', 3, 64)
	case absolute >= 1_000_000:
		return strconv.FormatFloat(value/1_000_000, 'f', 1, 64) + "M"
	case absolute >= 10_000:
		return strconv.FormatFloat(value/1_000, 'f', 1, 64) + "K"
	case absolute >= 100:
		return strconv.FormatFloat(value, 'f', 0, 64)
	default:
		return strconv.FormatFloat(value, 'f', 1, 64)
	}
}

func drawThickLine(canvas *image.RGBA, from, to image.Point, ink color.RGBA) {
	dx, dy := to.X-from.X, to.Y-from.Y
	steps := max(absInt(dx), absInt(dy))
	if steps == 0 {
		return
	}
	for step := 0; step <= steps; step++ {
		x := from.X + dx*step/steps
		y := from.Y + dy*step/steps
		draw.Draw(canvas, image.Rect(x, y, x+2, y+2), &image.Uniform{C: ink}, image.Point{}, draw.Src)
	}
}

func drawCircle(canvas *image.RGBA, center image.Point, radius int, ink color.RGBA) {
	for y := -radius; y <= radius; y++ {
		for x := -radius; x <= radius; x++ {
			distance := math.Hypot(float64(x), float64(y))
			if distance <= float64(radius) && distance >= float64(radius-2) {
				canvas.SetRGBA(center.X+x, center.Y+y, ink)
			}
		}
	}
}

func drawPieSlice(canvas *image.RGBA, center image.Point, radius int, start, end float64, ink color.RGBA) {
	for y := -radius; y <= radius; y++ {
		for x := -radius; x <= radius; x++ {
			if math.Hypot(float64(x), float64(y)) > float64(radius) {
				continue
			}
			angle := math.Atan2(float64(y), float64(x))
			if angle < -math.Pi/2 {
				angle += 2 * math.Pi
			}
			if angle >= start && angle < end {
				canvas.SetRGBA(center.X+x, center.Y+y, ink)
			}
		}
	}
}

func isASCIIChartText(value string) bool {
	for _, r := range value {
		if r > unicode.MaxASCII {
			return false
		}
	}
	return !strings.ContainsAny(value, "\r\n\t")
}

func absInt(value int) int {
	if value < 0 {
		return -value
	}
	return value
}
