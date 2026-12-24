package docgen

import (
	"bytes"
	"image/png"
	"strings"
	"testing"
)

func TestTableWidthFractionsAvoidOverflow(t *testing.T) {
	for _, test := range []struct {
		weights []float64
		want    []float64
	}{
		{weights: []float64{1e308, 1e308}, want: []float64{0.5, 0.5}},
		{weights: []float64{1e-308, 1e-308}, want: []float64{0.5, 0.5}},
		{weights: []float64{1, 3}, want: []float64{0.25, 0.75}},
	} {
		got := tableWidthFractions(test.weights)
		if len(got) != len(test.want) {
			t.Fatalf("tableWidthFractions(%v) length = %d", test.weights, len(got))
		}
		total := 0.0
		for index, fraction := range got {
			if fraction != test.want[index] {
				t.Fatalf("tableWidthFractions(%v)[%d] = %v, want %v", test.weights, index, fraction, test.want[index])
			}
			total += fraction
		}
		if total != 1 {
			t.Fatalf("tableWidthFractions(%v) total = %v", test.weights, total)
		}
	}
}

func TestChartExtremeFiniteRangeIsRejectedAndPieRemainsBounded(t *testing.T) {
	// 覆盖三种必须拒绝的笛卡尔范围：
	// 1) 正负极大值导致跨度本身溢出（span == +Inf）；
	// 2) 跨度有限但绝对量级过大，ReportLab 坐标缩放乘法仍会溢出（如 [0, 1e307]）；
	// 3) 同号巨大量级超出绝对值上限（如 [-1e308, -1e-308]）。
	cartesian := &ChartSpec{
		Kind:       "line",
		Categories: []string{"极小", "极大"},
		Series: []ChartSeries{
			{Name: "正负边界", Values: []float64{-1e308, 1e308}},
			{Name: "极小值", Values: []float64{-1e-308, 1e-308}},
		},
	}
	for _, kind := range []string{"bar", "line"} {
		t.Run(kind, func(t *testing.T) {
			spec := *cartesian
			spec.Kind = kind
			document := renderTextTestDocument(t, Block{Type: "chart", Chart: &spec})
			if issues := validateDocument(document); !hasIssuePath(issues, "document.blocks[0].chart.series") {
				t.Fatalf("overflowing chart range should fail validation: %#v", issues)
			}
		})
	}

	for _, values := range [][]float64{{0, 1e307}, {-1e308, -1e-308}, {9e299, -9e299}, {1e301, 1.0000001e301}} {
		for _, kind := range []string{"bar", "line"} {
			spec := &ChartSpec{
				Kind:       kind,
				Categories: []string{"甲", "乙"},
				Series:     []ChartSeries{{Name: "巨大有限值", Values: values}},
			}
			document := renderTextTestDocument(t, Block{Type: "chart", Chart: spec})
			if issues := validateDocument(document); !hasIssuePath(issues, "document.blocks[0].chart.series") {
				t.Fatalf("%s chart with values %v should fail validation: %#v", kind, values, issues)
			}
		}
	}

	// 上限边界内的巨大有限值仍应通过校验（span == 1e300、量级 == 1e300 均可安全渲染）。
	boundary := &ChartSpec{
		Kind:       "bar",
		Categories: []string{"甲", "乙"},
		Series:     []ChartSeries{{Name: "边界值", Values: []float64{0, 1e300}}},
	}
	boundaryDoc := renderTextTestDocument(t, Block{Type: "chart", Chart: boundary})
	if issues := validateDocument(boundaryDoc); hasIssuePath(issues, "document.blocks[0].chart.series") {
		t.Fatalf("chart range within the magnitude bound should pass validation: %#v", issues)
	}

	pie := &ChartSpec{
		Kind:       "pie",
		Categories: []string{"甲", "乙"},
		Series: []ChartSeries{
			{Name: "极大值", Values: []float64{1e308, 1e308}},
			{Name: "独立系列", Values: []float64{1e-308, 2e-308}},
		},
	}
	data, err := renderChartPNG(pie)
	if err != nil {
		t.Fatalf("render pie PNG: %v", err)
	}
	if _, err := png.Decode(bytes.NewReader(data)); err != nil {
		t.Fatalf("decode pie PNG: %v", err)
	}

	document := renderTextTestDocument(t, Block{Type: "chart", Chart: pie})
	output := renderTextTestOutput(t, FormatHTML, document, nil)
	html := string(output.Bytes)
	if strings.Contains(html, "NaN") || strings.Contains(html, "+Inf") || strings.Contains(html, "-Inf") {
		t.Fatalf("HTML chart contains non-finite coordinates:\n%s", html)
	}
	if !strings.Contains(html, "50%") {
		t.Fatalf("equal extreme pie slices should each be 50%%:\n%s", html)
	}
}
