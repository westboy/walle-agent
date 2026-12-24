package docgen

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

type pptxFakeRunner struct {
	run func(context.Context, string, []string, string, time.Duration) (string, string, int, error)
}

func (r pptxFakeRunner) Run(ctx context.Context, name string, args []string, workDir string, timeout time.Duration) (string, string, int, error) {
	return r.run(ctx, name, args, workDir, timeout)
}

func newTestPythonPPTXBackend(runner CommandRunner) *PythonPPTXBackend {
	backend := NewPythonPPTXBackend("fake-python", runner)
	backend.runtime.lookPath = func(name string) (string, error) {
		if name != "fake-python" {
			return "", exec.ErrNotFound
		}
		return "/fake/python", nil
	}
	return backend
}

func TestPythonPPTXBackendIDAndAvailability(t *testing.T) {
	var calls [][]string
	runner := pptxFakeRunner{run: func(_ context.Context, name string, args []string, _ string, _ time.Duration) (string, string, int, error) {
		if name != "/fake/python" {
			t.Fatalf("interpreter = %q", name)
		}
		calls = append(calls, append([]string(nil), args...))
		return "", "", 0, nil
	}}
	backend := newTestPythonPPTXBackend(runner)
	if backend.ID() != "python-pptx" {
		t.Fatalf("ID = %q", backend.ID())
	}
	if !backend.Available(context.Background()) {
		t.Fatal("backend should be available")
	}
	if len(calls) != 1 || !reflect.DeepEqual(calls[0], []string{"-I", "-c", "import pptx"}) {
		t.Fatalf("module probe args = %#v", calls)
	}
}

func TestPythonPPTXBackendMissingModuleAndCancellation(t *testing.T) {
	t.Run("module missing", func(t *testing.T) {
		runner := pptxFakeRunner{run: func(context.Context, string, []string, string, time.Duration) (string, string, int, error) {
			return "", "secret module error", 1, nil
		}}
		if newTestPythonPPTXBackend(runner).Available(context.Background()) {
			t.Fatal("backend should be unavailable without pptx module")
		}
	})
	t.Run("cancelled availability", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		runner := pptxFakeRunner{run: func(context.Context, string, []string, string, time.Duration) (string, string, int, error) {
			t.Fatal("cancelled probe should not start a process")
			return "", "", 0, nil
		}}
		if newTestPythonPPTXBackend(runner).Available(ctx) {
			t.Fatal("cancelled backend should be unavailable")
		}
	})
}

func TestPythonPPTXBackendConvertStagesIsolatedInputs(t *testing.T) {
	imageBytes := testPPTXPNG(t)
	deck := &DeckIR{SchemaVersion: 1, Size: "16:9", Slides: []DeckSlide{
		{Layout: "title", Title: "标题", Subtitle: "副标题"},
		{Layout: "blank", Placeholders: map[string]DeckPlaceholder{"body": {Runs: []InlineRun{{Text: "重点", Bold: true, Italic: true, Underline: true}}}, "image": {ImagePath: "./images/pixel.png"}}},
	}}
	assets := map[string]Asset{"images/pixel.png": {Path: "images/pixel.png", Bytes: imageBytes}}
	outputDir := t.TempDir()
	var captured struct {
		scriptPath string
		inputPath  string
		outputPath string
		workDir    string
		args       []string
		output     []byte
	}
	runner := pptxFakeRunner{run: func(_ context.Context, name string, args []string, workDir string, timeout time.Duration) (string, string, int, error) {
		if name != "/fake/python" {
			t.Fatalf("interpreter = %q", name)
		}
		if len(args) >= 3 && args[len(args)-1] == "import pptx" {
			return "", "", 0, nil
		}
		captured.args = append([]string(nil), args...)
		captured.workDir = workDir
		isolated := -1
		for index, arg := range args {
			if arg == "-I" {
				isolated = index
				break
			}
		}
		if isolated < 0 || len(args) != isolated+4 {
			t.Fatalf("render args missing isolated script/input/output: %#v", args)
		}
		captured.scriptPath = args[isolated+1]
		captured.inputPath = args[isolated+2]
		captured.outputPath = args[isolated+3]
		if timeout != 90*time.Second {
			t.Fatalf("timeout = %s", timeout)
		}
		if !filepath.IsAbs(captured.scriptPath) || !filepath.IsAbs(captured.inputPath) || !filepath.IsAbs(captured.outputPath) {
			t.Fatalf("paths must be absolute: %#v", captured)
		}
		if filepath.Dir(captured.scriptPath) != workDir || filepath.Dir(captured.inputPath) != workDir || filepath.Dir(captured.outputPath) != outputDir {
			t.Fatalf("render paths are not isolated correctly: %#v", captured)
		}
		if filepath.Base(captured.scriptPath) != "pptx_backend.py" || filepath.Base(captured.inputPath) != "deck.json" || filepath.Base(captured.outputPath) != "output.pptx" {
			t.Fatalf("unexpected fixed file names: %#v", captured)
		}
		script, err := os.ReadFile(captured.scriptPath)
		if err != nil || !bytes.Equal(script, pythonPPTXScript) {
			t.Fatalf("staged script mismatch: %v", err)
		}
		raw, err := os.ReadFile(captured.inputPath)
		if err != nil {
			t.Fatalf("read input: %v", err)
		}
		var input pptxRenderInput
		if err := json.Unmarshal(raw, &input); err != nil {
			t.Fatalf("decode input: %v", err)
		}
		if !reflect.DeepEqual(input.Deck, *normalizeDeckForRender(deck)) || input.Assets["images/pixel.png"] != "assets/image-000.png" {
			t.Fatalf("unexpected render input: %+v", input)
		}
		stagedImage, err := os.ReadFile(filepath.Join(workDir, filepath.FromSlash(input.Assets["images/pixel.png"])))
		if err != nil || !bytes.Equal(stagedImage, imageBytes) {
			t.Fatalf("staged image mismatch: %v", err)
		}
		captured.output = testPPTXBytes(t, validPPTXParts(2))
		if err := os.WriteFile(captured.outputPath, captured.output, 0o600); err != nil {
			t.Fatalf("write fake output: %v", err)
		}
		return "stdout secret", "stderr secret", 0, nil
	}}
	backend := newTestPythonPPTXBackend(runner)
	outputPath, issues, err := backend.Convert(context.Background(), RenderRequest{Format: FormatPPTX}, deck, assets, outputDir)
	if err != nil || len(issues) != 0 {
		t.Fatalf("Convert = (%q, %+v, %v)", outputPath, issues, err)
	}
	if outputPath != captured.outputPath {
		t.Fatalf("output path = %q, want %q", outputPath, captured.outputPath)
	}
	if err := inspectPPTX(captured.output, 2); err != nil {
		t.Fatalf("fake runner did not write a valid fixture: %v", err)
	}
	returned, err := os.ReadFile(outputPath)
	if err != nil || !bytes.Equal(returned, captured.output) {
		t.Fatalf("returned output path is not readable after staging cleanup: %v", err)
	}
	if _, err := os.Stat(captured.workDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("temporary conversion directory was not removed: %v", err)
	}
	if _, err := os.Stat(outputDir); err != nil {
		t.Fatalf("caller output directory should remain: %v", err)
	}
}

func TestPythonPPTXBackendConvertFailuresAreSanitized(t *testing.T) {
	secretCause := errors.New("secret runner error with C:\\host\\path")
	for _, test := range []struct {
		name      string
		run       func(context.Context, string, []string, string, time.Duration) (string, string, int, error)
		want      error
		wantCause error
	}{
		{
			name: "module missing",
			run: func(context.Context, string, []string, string, time.Duration) (string, string, int, error) {
				return "", "secret stderr", 1, nil
			},
			want: ErrBackendUnavailable,
		},
		{
			name: "nonzero exit",
			run: func(_ context.Context, _ string, args []string, _ string, _ time.Duration) (string, string, int, error) {
				if pptxRunnerIsModuleProbe(args) {
					return "", "", 0, nil
				}
				return "secret stdout", "secret stderr C:\\host\\path", 7, nil
			},
			want: ErrRenderFailed,
		},
		{
			name: "runner error",
			run: func(_ context.Context, _ string, args []string, _ string, _ time.Duration) (string, string, int, error) {
				if pptxRunnerIsModuleProbe(args) {
					return "", "", 0, nil
				}
				return "", "secret stderr", 0, secretCause
			},
			want:      ErrRenderFailed,
			wantCause: secretCause,
		},
		{
			name: "process start failure",
			run: func(_ context.Context, _ string, args []string, _ string, _ time.Duration) (string, string, int, error) {
				if pptxRunnerIsModuleProbe(args) {
					return "", "", 0, nil
				}
				return "", "", 0, exec.ErrNotFound
			},
			want:      ErrBackendUnavailable,
			wantCause: exec.ErrNotFound,
		},
		{
			name: "timeout",
			run: func(_ context.Context, _ string, args []string, _ string, _ time.Duration) (string, string, int, error) {
				if pptxRunnerIsModuleProbe(args) {
					return "", "", 0, nil
				}
				return "", "secret stderr", 0, context.DeadlineExceeded
			},
			want:      ErrPPTXBackendTimeout,
			wantCause: context.DeadlineExceeded,
		},
		{
			name: "missing output",
			run: func(_ context.Context, _ string, args []string, _ string, _ time.Duration) (string, string, int, error) {
				if pptxRunnerIsModuleProbe(args) {
					return "", "", 0, nil
				}
				return "", "", 0, nil
			},
			want: ErrRenderFailed,
		},
		{
			name: "invalid output",
			run: func(_ context.Context, _ string, args []string, _ string, _ time.Duration) (string, string, int, error) {
				if pptxRunnerIsModuleProbe(args) {
					return "", "", 0, nil
				}
				output := args[len(args)-1]
				if err := os.WriteFile(output, []byte("not a zip"), 0o600); err != nil {
					t.Fatalf("write invalid output: %v", err)
				}
				return "", "secret stderr", 0, nil
			},
			want: ErrRenderFailed,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			var workDir string
			runner := pptxFakeRunner{run: func(ctx context.Context, name string, args []string, dir string, timeout time.Duration) (string, string, int, error) {
				if !pptxRunnerIsModuleProbe(args) {
					workDir = dir
				}
				return test.run(ctx, name, args, dir, timeout)
			}}
			deck := &DeckIR{SchemaVersion: 1, Size: "16:9", Slides: []DeckSlide{{Layout: "blank"}}}
			outputPath, _, err := newTestPythonPPTXBackend(runner).Convert(context.Background(), RenderRequest{Format: FormatPPTX}, deck, nil, t.TempDir())
			if !errors.Is(err, test.want) {
				t.Fatalf("Convert error = %v, want %v", err, test.want)
			}
			if test.wantCause != nil && !errors.Is(err, test.wantCause) {
				t.Fatalf("error lost cause %v: %v", test.wantCause, err)
			}
			if outputPath != "" {
				t.Fatalf("failed conversion returned path %q", outputPath)
			}
			if strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), `C:\host`) || strings.Contains(err.Error(), "stderr") {
				t.Fatalf("error leaked process or host details: %v", err)
			}
			if workDir != "" {
				if _, statErr := os.Stat(workDir); !errors.Is(statErr, os.ErrNotExist) {
					t.Fatalf("temporary conversion directory was not removed: %v", statErr)
				}
			}
		})
	}
}

func TestPythonPPTXBackendCancellationCleansTemporaryDirectory(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var workDir string
	runner := pptxFakeRunner{run: func(_ context.Context, _ string, args []string, dir string, _ time.Duration) (string, string, int, error) {
		if pptxRunnerIsModuleProbe(args) {
			return "", "", 0, nil
		}
		workDir = dir
		cancel()
		return "", "secret stderr", 0, context.Canceled
	}}
	deck := &DeckIR{SchemaVersion: 1, Size: "16:9", Slides: []DeckSlide{{Layout: "blank"}}}
	outputPath, _, err := newTestPythonPPTXBackend(runner).Convert(ctx, RenderRequest{Format: FormatPPTX}, deck, nil, t.TempDir())
	if !errors.Is(err, context.Canceled) || outputPath != "" {
		t.Fatalf("Convert = (%q, %v), want empty/context.Canceled", outputPath, err)
	}
	if _, err := os.Stat(workDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("temporary conversion directory was not removed: %v", err)
	}
}

func TestPythonPPTXBackendRejectsInvalidInputsBeforeRunning(t *testing.T) {
	runner := pptxFakeRunner{run: func(context.Context, string, []string, string, time.Duration) (string, string, int, error) {
		t.Fatal("invalid input should not start Python")
		return "", "", 0, nil
	}}
	backend := newTestPythonPPTXBackend(runner)
	valid := &DeckIR{SchemaVersion: 1, Size: "16:9", Slides: []DeckSlide{{Layout: "blank"}}}
	if _, issues, err := backend.Convert(context.Background(), RenderRequest{Format: FormatPPTX}, nil, nil, ""); !errors.Is(err, ErrValidation) || !hasIssuePath(issues, "deck") {
		t.Fatalf("nil deck = (%+v, %v)", issues, err)
	}
	if _, issues, err := backend.Convert(context.Background(), RenderRequest{Format: FormatDOCX}, valid, nil, ""); !errors.Is(err, ErrValidation) || !hasIssuePath(issues, "format") {
		t.Fatalf("wrong format = (%+v, %v)", issues, err)
	}
	withImage := &DeckIR{SchemaVersion: 1, Size: "16:9", Slides: []DeckSlide{{Layout: "blank", Placeholders: map[string]DeckPlaceholder{"image": {ImagePath: "a.png"}}}}}
	if _, issues, err := backend.Convert(context.Background(), RenderRequest{Format: FormatPPTX}, withImage, nil, ""); !errors.Is(err, ErrValidation) || !hasIssuePath(issues, "deck.slides[0].placeholders.image.imagePath") {
		t.Fatalf("missing asset = (%+v, %v)", issues, err)
	}
	if _, issues, err := backend.Convert(context.Background(), RenderRequest{Format: FormatPPTX}, withImage, map[string]Asset{"a.png": {Bytes: []byte("bad image")}}, ""); !errors.Is(err, ErrValidation) || !hasIssuePath(issues, "deck.slides[0].placeholders.image.imagePath") {
		t.Fatalf("invalid asset = (%+v, %v)", issues, err)
	}
}

func pptxRunnerIsModuleProbe(args []string) bool {
	return len(args) > 0 && args[len(args)-1] == "import pptx"
}

func testPPTXPNG(t *testing.T) []byte {
	t.Helper()
	var buffer bytes.Buffer
	picture := image.NewRGBA(image.Rect(0, 0, 1, 1))
	if err := png.Encode(&buffer, picture); err != nil {
		t.Fatalf("encode PNG: %v", err)
	}
	return buffer.Bytes()
}

type pptxTestPart struct {
	name string
	data string
}

func testPPTXBytes(t *testing.T, parts map[string]string) []byte {
	t.Helper()
	names := make([]string, 0, len(parts))
	for name := range parts {
		names = append(names, name)
	}
	// The fixture only needs deterministic bytes, not OOXML part ordering.
	for index := 1; index < len(names); index++ {
		for current := index; current > 0 && names[current] < names[current-1]; current-- {
			names[current], names[current-1] = names[current-1], names[current]
		}
	}
	entries := make([]pptxTestPart, 0, len(names))
	for _, name := range names {
		entries = append(entries, pptxTestPart{name: name, data: parts[name]})
	}
	return makeTestPPTXZip(t, entries)
}

func makeTestPPTXZip(t *testing.T, parts []pptxTestPart) []byte {
	t.Helper()
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	for _, part := range parts {
		entry, err := writer.Create(part.name)
		if err != nil {
			t.Fatalf("create ZIP part: %v", err)
		}
		if _, err := entry.Write([]byte(part.data)); err != nil {
			t.Fatalf("write ZIP part: %v", err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close ZIP: %v", err)
	}
	return buffer.Bytes()
}

func validPPTXParts(slides int) map[string]string {
	var slideOverrides strings.Builder
	for index := 1; index <= slides; index++ {
		fmt.Fprintf(&slideOverrides, `<Override PartName="/ppt/slides/slide%d.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.slide+xml"/>`, index)
	}
	parts := map[string]string{
		"[Content_Types].xml": fmt.Sprintf(`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">
			<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>
			<Default Extension="xml" ContentType="application/xml"/>
			<Default Extension="png" ContentType="image/png"/>
			<Override PartName="/ppt/presentation.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.presentation.main+xml"/>
			<Override PartName="/ppt/slideMasters/slideMaster1.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.slideMaster+xml"/>
			<Override PartName="/ppt/slideLayouts/slideLayout1.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.slideLayout+xml"/>
			<Override PartName="/ppt/theme/theme1.xml" ContentType="application/vnd.openxmlformats-officedocument.theme+xml"/>
			%s
		</Types>`, slideOverrides.String()),
		"_rels/.rels": `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
			<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="ppt/presentation.xml"/>
		</Relationships>`,
		"ppt/presentation.xml":                         fmt.Sprintf(`<p:presentation xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><p:sldMasterIdLst><p:sldMasterId id="2147483648" r:id="rId1"/></p:sldMasterIdLst><p:sldIdLst>%s</p:sldIdLst><p:sldSz cx="12192000" cy="6858000" type="screen16x9"/></p:presentation>`, pptxSlideIDList(slides)),
		"ppt/_rels/presentation.xml.rels":              fmt.Sprintf(`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slideMaster" Target="slideMasters/slideMaster1.xml"/>%s</Relationships>`, pptxSlideRelationships(slides)),
		"ppt/slideMasters/slideMaster1.xml":            `<p:sldMaster xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><p:cSld><p:spTree/></p:cSld><p:clrMap bg1="lt1" tx1="dk1" bg2="lt2" tx2="dk2" accent1="accent1" accent2="accent2" accent3="accent3" accent4="accent4" accent5="accent5" accent6="accent6" hlink="hlink" folHlink="folHlink"/><p:sldLayoutIdLst><p:sldLayoutId id="2147483649" r:id="rId1"/></p:sldLayoutIdLst></p:sldMaster>`,
		"ppt/slideMasters/_rels/slideMaster1.xml.rels": `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slideLayout" Target="../slideLayouts/slideLayout1.xml"/><Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/theme" Target="../theme/theme1.xml"/></Relationships>`,
		"ppt/slideLayouts/slideLayout1.xml":            `<p:sldLayout xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main"><p:cSld name="Blank"><p:spTree/></p:cSld><p:clrMapOvr><a:masterClrMapping xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main"/></p:clrMapOvr></p:sldLayout>`,
		"ppt/slideLayouts/_rels/slideLayout1.xml.rels": `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slideMaster" Target="../slideMasters/slideMaster1.xml"/></Relationships>`,
		"ppt/theme/theme1.xml":                         `<a:theme xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" name="Office Theme"><a:themeElements/></a:theme>`,
	}
	for index := 1; index <= slides; index++ {
		parts[fmt.Sprintf("ppt/slides/slide%d.xml", index)] = `<p:sld xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main"><p:cSld><p:spTree/></p:cSld><p:clrMapOvr><a:masterClrMapping xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main"/></p:clrMapOvr></p:sld>`
		parts[fmt.Sprintf("ppt/slides/_rels/slide%d.xml.rels", index)] = fmt.Sprintf(`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slideLayout" Target="../slideLayouts/slideLayout1.xml"/></Relationships>`)
	}
	return parts
}

func pptxSlideIDList(slides int) string {
	var builder strings.Builder
	for index := 1; index <= slides; index++ {
		fmt.Fprintf(&builder, `<p:sldId id="%d" r:id="rId%d"/>`, index+255, index+1)
	}
	return builder.String()
}

func pptxSlideRelationships(slides int) string {
	var builder strings.Builder
	for index := 1; index <= slides; index++ {
		fmt.Fprintf(&builder, `<Relationship Id="rId%d" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide" Target="slides/slide%d.xml"/>`, index+1, index)
	}
	return builder.String()
}

func TestPPTXInspectAcceptsValidPackage(t *testing.T) {
	for _, slides := range []int{1, 3, 100} {
		if err := inspectPPTX(testPPTXBytes(t, validPPTXParts(slides)), slides); err != nil {
			t.Fatalf("inspectPPTX(%d slides): %v", slides, err)
		}
	}
	parts := validPPTXParts(1)
	entries := []pptxTestPart{{name: "ppt/media/", data: ""}, {name: "ppt/media/image.png", data: "binary image"}}
	for name, data := range parts {
		entries = append(entries, pptxTestPart{name: name, data: data})
	}
	if err := inspectPPTX(makeTestPPTXZip(t, entries), 1); err != nil {
		t.Fatalf("inspectPPTX with directory and binary parts: %v", err)
	}
	if err := inspectPPTX([]byte("not a zip"), 1); err == nil {
		t.Fatal("inspectPPTX should reject invalid ZIP")
	}
	if err := inspectPPTX(testPPTXBytes(t, validPPTXParts(1)), 0); err == nil {
		t.Fatal("inspectPPTX should reject invalid expected count")
	}
}

func TestPPTXInspectRejectsMissingSlidesAndCountMismatch(t *testing.T) {
	parts := validPPTXParts(1)
	if err := inspectPPTX(testPPTXBytes(t, parts), 2); err == nil {
		t.Fatal("inspectPPTX should reject fewer slides than expected")
	}
	parts["ppt/slides/slide2.xml"] = `<p:sld/>`
	if err := inspectPPTX(testPPTXBytes(t, parts), 1); err == nil {
		t.Fatal("inspectPPTX should reject more slides than expected")
	}
	delete(parts, "ppt/slides/slide1.xml")
	if err := inspectPPTX(testPPTXBytes(t, parts), 2); err == nil {
		t.Fatal("inspectPPTX should reject a missing slide part")
	}
}

func TestPPTXInspectRejectsUnsafeAndActiveContent(t *testing.T) {
	for _, name := range []string{
		"../escape.xml",
		"ppt/../../escape.xml",
		"/absolute.xml",
		`C:\absolute.xml`,
		`ppt\slides\slide1.xml`,
		"ppt/vbaProject.bin",
		"ppt/activeX/control.xml",
		"ppt/embeddings/oleObject1.bin",
		"ppt/customUI/customUI.xml",
	} {
		t.Run(name, func(t *testing.T) {
			parts := validPPTXParts(1)
			parts[name] = "<root/>"
			if err := inspectPPTX(testPPTXBytes(t, parts), 1); err == nil {
				t.Fatalf("inspectPPTX should reject part %q", name)
			}
		})
	}
	t.Run("duplicate part", func(t *testing.T) {
		entries := []pptxTestPart{{name: "ppt/slides/slide1.xml", data: "<p:sld/>"}, {name: "ppt/slides/slide1.xml", data: "<p:sld/>"}}
		if err := inspectPPTX(makeTestPPTXZip(t, entries), 1); err == nil {
			t.Fatal("inspectPPTX should reject duplicate parts")
		}
	})
	t.Run("case insensitive duplicate", func(t *testing.T) {
		parts := validPPTXParts(1)
		parts["PPT/slides/slide1.xml"] = "<p:sld/>"
		if err := inspectPPTX(testPPTXBytes(t, parts), 1); err == nil {
			t.Fatal("inspectPPTX should reject case-insensitive duplicate parts")
		}
	})
	t.Run("missing required part", func(t *testing.T) {
		parts := validPPTXParts(1)
		delete(parts, "_rels/.rels")
		if err := inspectPPTX(testPPTXBytes(t, parts), 1); err == nil {
			t.Fatal("inspectPPTX should reject a missing required part")
		}
	})
}

func TestPPTXInspectRejectsBrokenOOXMLStructure(t *testing.T) {
	for _, test := range []struct {
		name   string
		mutate func(map[string]string)
	}{
		{name: "missing slide content type", mutate: func(parts map[string]string) {
			parts["[Content_Types].xml"] = strings.Replace(parts["[Content_Types].xml"], `<Default Extension="xml" ContentType="application/xml"/>`, "", 1)
			parts["[Content_Types].xml"] = strings.Replace(parts["[Content_Types].xml"], `<Override PartName="/ppt/slides/slide1.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.slide+xml"/>`, "", 1)
		}},
		{name: "missing officeDocument root relationship", mutate: func(parts map[string]string) {
			parts["_rels/.rels"] = `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"/>`
		}},
		{name: "external non hyperlink root relationship", mutate: func(parts map[string]string) {
			parts["_rels/.rels"] = strings.Replace(parts["_rels/.rels"], `</Relationships>`, `<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="https://example.invalid/presentation.xml" TargetMode="External"/></Relationships>`, 1)
		}},
		{name: "missing presentation slide reference", mutate: func(parts map[string]string) {
			parts["ppt/presentation.xml"] = strings.Replace(parts["ppt/presentation.xml"], `<p:sldId id="256" r:id="rId2"/>`, "", 1)
		}},
		{name: "slide relationship points to missing part", mutate: func(parts map[string]string) {
			parts["ppt/slides/_rels/slide1.xml.rels"] = `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slideLayout" Target="../slideLayouts/missing.xml"/></Relationships>`
		}},
		{name: "slide missing layout relationship", mutate: func(parts map[string]string) {
			parts["ppt/slides/_rels/slide1.xml.rels"] = `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"/>`
		}},
		{name: "master missing theme relationship", mutate: func(parts map[string]string) {
			parts["ppt/slideMasters/_rels/slideMaster1.xml.rels"] = strings.Replace(parts["ppt/slideMasters/_rels/slideMaster1.xml.rels"], `<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/theme" Target="../theme/theme1.xml"/>`, "", 1)
		}},
		{name: "layout missing master relationship", mutate: func(parts map[string]string) {
			parts["ppt/slideLayouts/_rels/slideLayout1.xml.rels"] = `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"/>`
		}},
		{name: "wrong presentation root", mutate: func(parts map[string]string) {
			parts["ppt/presentation.xml"] = `<p:notes xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main"/>`
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			parts := validPPTXParts(1)
			test.mutate(parts)
			if err := inspectPPTX(testPPTXBytes(t, parts), 1); err == nil {
				t.Fatal("inspectPPTX should reject a structurally invalid PPTX package")
			}
		})
	}
}

func TestPPTXInspectRejectsPackageAndCancellationLimits(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := inspectPPTXContext(ctx, testPPTXBytes(t, validPPTXParts(1)), 1); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled inspection = %v, want context.Canceled", err)
	}
	entries := make([]pptxTestPart, 0, maxPPTXEntries+1)
	for index := 0; index <= maxPPTXEntries; index++ {
		entries = append(entries, pptxTestPart{name: fmt.Sprintf("ppt/extra/part-%04d.xml", index), data: "<part/>"})
	}
	if err := inspectPPTX(makeTestPPTXZip(t, entries), 1); err == nil {
		t.Fatal("inspectPPTX should reject packages with too many entries")
	}
}

func TestPPTXInspectRejectsMalformedXML(t *testing.T) {
	for _, test := range []struct {
		name string
		part string
		data string
	}{
		{name: "truncated", part: "ppt/slides/slide1.xml", data: `<p:sld>`},
		{name: "multiple roots", part: "ppt/slides/slide1.xml", data: `<p:sld/><p:sld/>`},
		{name: "empty", part: "ppt/slides/slide1.xml", data: ""},
		{name: "DTD", part: "ppt/slides/slide1.xml", data: `<!DOCTYPE p:sld [<!ENTITY x "value">]><p:sld>&x;</p:sld>`},
	} {
		t.Run(test.name, func(t *testing.T) {
			parts := validPPTXParts(1)
			parts[test.part] = test.data
			if err := inspectPPTX(testPPTXBytes(t, parts), 1); err == nil {
				t.Fatal("inspectPPTX should reject malformed XML")
			}
		})
	}
}
