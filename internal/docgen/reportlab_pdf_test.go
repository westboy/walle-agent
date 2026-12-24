package docgen

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

func reportLabPDFBackendForTest(runner CommandRunner) *ReportLabBackend {
	backend := NewReportLabBackend("", runner)
	backend.python.lookPath = func(name string) (string, error) {
		if runtime.GOOS == "windows" && name == "py" {
			return `C:\fake\py.exe`, nil
		}
		return filepath.Join(`C:\fake`, name), nil
	}
	return backend
}

func TestReportLabConvertIRWritesIsolatedInputsAndAssets(t *testing.T) {
	outDir := filepath.Join(t.TempDir(), "out")
	assetBytes := []byte("fake image bytes")
	document := &DocumentIR{
		SchemaVersion: 1,
		Meta:          DocumentMeta{Title: "报告 <标题>"},
		Page:          PageSpec{Size: "A4"},
		Blocks: []Block{
			{Type: "paragraph", Text: "正文"},
			{Type: "image", Path: "images/风景.png"},
		},
	}
	assets := map[string]Asset{"images/风景.png": {Path: "images/风景.png", Bytes: assetBytes, ContentType: "image/png"}}
	var scriptPath, inputPath, outputPath, workDir string
	var capturedArgs []string
	runner := pythonRuntimeTestRunner{run: func(_ context.Context, name string, args []string, currentWorkDir string, timeout time.Duration) (string, string, int, error) {
		if name == "" || timeout <= 0 {
			t.Fatalf("invalid interpreter/timeout: %q %s", name, timeout)
		}
		if pythonRuntimeTestArgsHave(args, "-c") {
			if !reflect.DeepEqual(args[len(args)-2:], []string{"-c", "import reportlab"}) {
				t.Fatalf("module probe args = %#v", args)
			}
			return "", "", 0, nil
		}
		if len(args) < 4 {
			t.Fatalf("script args = %#v", args)
		}
		scriptPath, inputPath, outputPath = args[len(args)-3], args[len(args)-2], args[len(args)-1]
		capturedArgs = append([]string(nil), args...)
		workDir = currentWorkDir
		scriptBytes, err := os.ReadFile(scriptPath)
		if err != nil {
			t.Fatalf("read script: %v", err)
		}
		if !bytes.Equal(scriptBytes, reportLabPDFScript) {
			t.Fatal("embedded script was not written intact")
		}
		if filepath.Dir(scriptPath) != filepath.Dir(outDir) || filepath.Dir(inputPath) != filepath.Dir(outDir) {
			t.Fatalf("temporary files are outside outDir parent: script=%q input=%q", scriptPath, inputPath)
		}
		inputBytes, err := os.ReadFile(inputPath)
		if err != nil {
			t.Fatalf("read input: %v", err)
		}
		var input reportLabPDFInput
		if err := json.Unmarshal(inputBytes, &input); err != nil {
			t.Fatalf("decode input: %v", err)
		}
		if input.Document == nil || input.Document.Meta.Title != document.Meta.Title || len(input.Document.Blocks) != 2 {
			t.Fatalf("unexpected document input: %+v", input.Document)
		}
		assetPath := input.Assets["images/风景.png"]
		if assetPath == "" || !filepath.IsAbs(assetPath) || filepath.Dir(assetPath) != filepath.Join(filepath.Dir(outDir), "in", "assets") {
			t.Fatalf("asset path is not an absolute safe path: %q", assetPath)
		}
		for _, char := range filepath.Base(assetPath) {
			if char > 127 {
				t.Fatalf("asset filename is not ASCII-safe: %q", assetPath)
			}
		}
		writtenAsset, err := os.ReadFile(assetPath)
		if err != nil || !bytes.Equal(writtenAsset, assetBytes) {
			t.Fatalf("asset bytes mismatch: %v", err)
		}
		if err := os.WriteFile(outputPath, testPDFBytes(1), 0o600); err != nil {
			t.Fatalf("write fake output: %v", err)
		}
		return "stdout must not leak", "stderr must not leak", 0, nil
	}}
	backend := reportLabPDFBackendForTest(runner)
	if backend.ID() != "reportlab" {
		t.Fatalf("ID = %q", backend.ID())
	}
	output, issues, err := backend.ConvertIR(context.Background(), RenderRequest{Format: FormatPDF}, document, assets, outDir)
	if err != nil {
		t.Fatalf("ConvertIR: %v", err)
	}
	if output != filepath.Join(outDir, "output.pdf") || outputPath != output {
		t.Fatalf("output = %q, runner output = %q", output, outputPath)
	}
	if _, err := os.Stat(output); err != nil {
		t.Fatalf("output file missing: %v", err)
	}
	wantScriptArgs := []string{"-I", scriptPath, inputPath, outputPath}
	if runtime.GOOS == "windows" {
		wantScriptArgs = append([]string{"-3"}, wantScriptArgs...)
	}
	if !reflect.DeepEqual(capturedArgs, wantScriptArgs) {
		t.Fatalf("script args = %#v, want %#v", capturedArgs, wantScriptArgs)
	}
	if workDir != filepath.Dir(outDir) {
		t.Fatalf("workDir = %q, want %q", workDir, filepath.Dir(outDir))
	}
	if len(issues) == 0 || issues[0].Code != "pdf_reportlab_layout" {
		t.Fatalf("layout warning missing: %#v", issues)
	}
	for _, temporary := range []string{scriptPath, inputPath} {
		if _, err := os.Stat(temporary); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("temporary file was not removed: %q %v", temporary, err)
		}
	}
}

func TestReportLabConvertIRCommandArguments(t *testing.T) {
	outDir := filepath.Join(t.TempDir(), "out")
	var captured []string
	backend := reportLabPDFBackendForTest(pythonRuntimeTestRunner{run: func(_ context.Context, _ string, args []string, _ string, _ time.Duration) (string, string, int, error) {
		if pythonRuntimeTestArgsHave(args, "-c") {
			return "", "", 0, nil
		}
		captured = append([]string(nil), args...)
		return "", "", 0, nil
	}})
	output, _, err := backend.ConvertIR(context.Background(), RenderRequest{Format: FormatPDF}, &DocumentIR{SchemaVersion: 1, Blocks: []Block{}}, nil, outDir)
	if err != nil {
		t.Fatalf("ConvertIR: %v", err)
	}
	want := []string{"-I", captured[len(captured)-3], captured[len(captured)-2], output}
	if runtime.GOOS == "windows" {
		want = append([]string{"-3"}, want...)
	}
	if !reflect.DeepEqual(captured, want) {
		t.Fatalf("script args = %#v, want %#v", captured, want)
	}
}

func TestReportLabConvertIRModuleMissingIsSanitized(t *testing.T) {
	calls := 0
	backend := reportLabPDFBackendForTest(pythonRuntimeTestRunner{run: func(context.Context, string, []string, string, time.Duration) (string, string, int, error) {
		calls++
		return "", "secret stderr C:\\private\\site-packages", 1, nil
	}})
	outDir := filepath.Join(t.TempDir(), "out")
	output, issues, err := backend.ConvertIR(context.Background(), RenderRequest{Format: FormatPDF}, &DocumentIR{SchemaVersion: 1, Blocks: []Block{}}, nil, outDir)
	if !errors.Is(err, ErrBackendUnavailable) || output != "" || issues != nil {
		t.Fatalf("ConvertIR = (%q, %#v, %v)", output, issues, err)
	}
	if strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), `C:\private`) || calls != 1 {
		t.Fatalf("module failure leaked details or ran script: calls=%d err=%v", calls, err)
	}
}

func TestReportLabConvertIRRunFailuresAreSanitized(t *testing.T) {
	t.Run("nonzero exit", func(t *testing.T) {
		backend := reportLabPDFBackendForTest(pythonRuntimeTestRunner{run: func(_ context.Context, _ string, args []string, _ string, _ time.Duration) (string, string, int, error) {
			if pythonRuntimeTestArgsHave(args, "-c") {
				return "", "", 0, nil
			}
			return "", "secret stderr C:\\private\\render.py", 7, nil
		}})
		outDir := filepath.Join(t.TempDir(), "out")
		_, _, err := backend.ConvertIR(context.Background(), RenderRequest{Format: FormatPDF}, &DocumentIR{SchemaVersion: 1, Blocks: []Block{}}, nil, outDir)
		if !errors.Is(err, ErrPDFConvertFailed) || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), outDir) {
			t.Fatalf("conversion failure = %v", err)
		}
	})

	t.Run("backend timeout", func(t *testing.T) {
		backend := reportLabPDFBackendForTest(pythonRuntimeTestRunner{run: func(_ context.Context, _ string, args []string, _ string, _ time.Duration) (string, string, int, error) {
			if pythonRuntimeTestArgsHave(args, "-c") {
				return "", "", 0, nil
			}
			return "", "", 0, context.DeadlineExceeded
		}})
		outDir := filepath.Join(t.TempDir(), "out")
		_, _, err := backend.ConvertIR(context.Background(), RenderRequest{Format: FormatPDF}, &DocumentIR{SchemaVersion: 1, Blocks: []Block{}}, nil, outDir)
		if !errors.Is(err, ErrPDFBackendTimeout) || !errors.Is(err, context.DeadlineExceeded) || strings.Contains(err.Error(), outDir) {
			t.Fatalf("timeout failure = %v", err)
		}
	})

	t.Run("process start failure", func(t *testing.T) {
		backend := reportLabPDFBackendForTest(pythonRuntimeTestRunner{run: func(_ context.Context, _ string, args []string, _ string, _ time.Duration) (string, string, int, error) {
			if pythonRuntimeTestArgsHave(args, "-c") {
				return "", "", 0, nil
			}
			return "", "", 0, exec.ErrNotFound
		}})
		outDir := filepath.Join(t.TempDir(), "out")
		_, _, err := backend.ConvertIR(context.Background(), RenderRequest{Format: FormatPDF}, &DocumentIR{SchemaVersion: 1, Blocks: []Block{}}, nil, outDir)
		if !errors.Is(err, ErrBackendUnavailable) || !errors.Is(err, exec.ErrNotFound) || strings.Contains(err.Error(), outDir) {
			t.Fatalf("start failure = %v", err)
		}
	})
}

func TestReportLabConvertIRCancellation(t *testing.T) {
	t.Run("before conversion", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		calls := 0
		backend := reportLabPDFBackendForTest(pythonRuntimeTestRunner{run: func(context.Context, string, []string, string, time.Duration) (string, string, int, error) {
			calls++
			return "", "", 0, nil
		}})
		_, _, err := backend.ConvertIR(ctx, RenderRequest{Format: FormatPDF}, &DocumentIR{SchemaVersion: 1, Blocks: []Block{}}, nil, t.TempDir())
		if err != context.Canceled || calls != 0 {
			t.Fatalf("ConvertIR = %v, calls=%d", err, calls)
		}
	})

	t.Run("during script", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		backend := reportLabPDFBackendForTest(pythonRuntimeTestRunner{run: func(_ context.Context, _ string, args []string, _ string, _ time.Duration) (string, string, int, error) {
			if pythonRuntimeTestArgsHave(args, "-c") {
				return "", "", 0, nil
			}
			cancel()
			return "", "", 0, context.Canceled
		}})
		_, _, err := backend.ConvertIR(ctx, RenderRequest{Format: FormatPDF}, &DocumentIR{SchemaVersion: 1, Blocks: []Block{}}, nil, t.TempDir())
		if err != context.Canceled {
			t.Fatalf("ConvertIR = %v, want context.Canceled", err)
		}
	})
}

func TestReportLabWarnings(t *testing.T) {
	document := &DocumentIR{SchemaVersion: 1, Blocks: []Block{{
		Type: "chart",
		Chart: &ChartSpec{
			Kind:       "bar",
			Title:      "中文标题",
			Categories: []string{"分类甲", "Category B"},
			Series:     []ChartSeries{{Name: "系列一", Values: []float64{1, 2}}},
		},
	}}}
	issues := reportLabWarnings(RenderRequest{}, document)
	if len(issues) != 2 || issues[0].Code != "pdf_reportlab_layout" || issues[1].Code != "chart_label_fallback" {
		t.Fatalf("warnings = %#v", issues)
	}
	document.Blocks[0].Chart.Title = "ASCII title"
	document.Blocks[0].Chart.Categories = []string{"A", "B"}
	document.Blocks[0].Chart.Series[0].Name = "Series"
	if issues := reportLabWarnings(RenderRequest{}, document); len(issues) != 1 || issues[0].Code != "pdf_reportlab_layout" {
		t.Fatalf("ASCII chart warnings = %#v", issues)
	}
	if issues := reportLabWarnings(RenderRequest{Template: "compact"}, document); len(issues) != 2 || issues[1].Code != "pdf_reportlab_template_ignored" {
		t.Fatalf("template warning = %#v", issues)
	}
}
