package docgen

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

type pdfFakeRunner struct {
	run func(context.Context, string, []string, string, time.Duration) (string, string, int, error)
}

func (r pdfFakeRunner) Run(ctx context.Context, name string, args []string, workDir string, timeout time.Duration) (string, string, int, error) {
	return r.run(ctx, name, args, workDir, timeout)
}

type pdfStubBackend struct {
	id          string
	available   bool
	availableFn func(context.Context) bool
	supports    bool
	convert     func(context.Context, string, string) (string, error)
}

func (b *pdfStubBackend) ID() string { return b.id }
func (b *pdfStubBackend) Available(ctx context.Context) bool {
	if b.availableFn != nil {
		return b.availableFn(ctx)
	}
	return b.available
}
func (b *pdfStubBackend) SupportsInput(format Format) bool { return b.supports && format == FormatDOCX }
func (b *pdfStubBackend) Convert(ctx context.Context, src, out string) (string, error) {
	return b.convert(ctx, src, out)
}

func TestPDFBackendCommandIsolationAndSuccess(t *testing.T) {
	executable := writePDFFakeExecutable(t)
	fixture := testPDFBytes(1)
	var captured struct {
		name       string
		args       []string
		workDir    string
		timeout    time.Duration
		outDir     string
		inputPath  string
		profileURL string
	}
	runner := pdfFakeRunner{run: func(ctx context.Context, name string, args []string, workDir string, timeout time.Duration) (string, string, int, error) {
		captured.name = name
		captured.args = append([]string(nil), args...)
		captured.workDir = workDir
		captured.timeout = timeout
		for index, arg := range args {
			switch {
			case arg == "--outdir" && index+1 < len(args):
				captured.outDir = args[index+1]
			case strings.HasPrefix(arg, "-env:UserInstallation="):
				captured.profileURL = strings.TrimPrefix(arg, "-env:UserInstallation=")
			}
		}
		captured.inputPath = args[len(args)-1]
		input, err := os.ReadFile(captured.inputPath)
		if err != nil {
			t.Fatalf("read conversion input: %v", err)
		}
		if !bytes.HasPrefix(input, []byte("PK")) {
			t.Fatal("conversion input is not a DOCX ZIP")
		}
		if err := os.WriteFile(filepath.Join(captured.outDir, "input.pdf"), fixture, 0o600); err != nil {
			t.Fatalf("write fake PDF: %v", err)
		}
		return "stdout must not leak", "stderr must not leak", 0, nil
	}}
	engine := NewEngine(Config{LibreOfficePath: executable, Runner: runner, IRPDFBackends: []IRPDFBackend{}})
	req := pdfTestRequest(t, "")
	if err := engine.ValidateInput(context.Background(), req); err != nil {
		t.Fatalf("ValidateInput: %v", err)
	}
	output, err := engine.Render(context.Background(), req, nil)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if output.Format != FormatPDF || !bytes.Equal(output.Bytes, fixture) {
		t.Fatalf("unexpected PDF output: format=%s bytes=%d", output.Format, len(output.Bytes))
	}
	if output.Report.RequestedFormat != "pdf" || output.Report.ActualFormat != "pdf" || output.Report.Renderer != "libreoffice-pdf" || output.Report.BackendUsed != "libreoffice" || output.Report.Degraded {
		t.Fatalf("unexpected PDF report: %+v", output.Report)
	}
	if output.Report.Stats["pages"] != 1 {
		t.Fatalf("pages = %d, want 1", output.Report.Stats["pages"])
	}
	if captured.name != executable || captured.timeout != 90*time.Second {
		t.Fatalf("unexpected command name/timeout: %q %s", captured.name, captured.timeout)
	}
	wantArgs := []string{
		"--headless", "--norestore", "--nolockcheck", "--nodefault", "--nofirststartwizard", "--nologo",
		"-env:UserInstallation=" + captured.profileURL,
		"--convert-to", "pdf", "--outdir", captured.outDir, captured.inputPath,
	}
	if !reflect.DeepEqual(captured.args, wantArgs) {
		t.Fatalf("unexpected command args:\n got %#v\nwant %#v", captured.args, wantArgs)
	}
	if !filepath.IsAbs(captured.outDir) || !filepath.IsAbs(captured.inputPath) || captured.workDir != filepath.Dir(captured.outDir) {
		t.Fatalf("paths are not isolated absolute paths: out=%q in=%q work=%q", captured.outDir, captured.inputPath, captured.workDir)
	}
	if filepath.Base(captured.inputPath) != "input.docx" || filepath.Base(captured.outDir) != "out" || !strings.HasSuffix(filepath.ToSlash(captured.profileURL), "/profile") || !strings.HasPrefix(captured.profileURL, "file:///") {
		t.Fatalf("unexpected fixed conversion layout: in=%q out=%q profile=%q", captured.inputPath, captured.outDir, captured.profileURL)
	}
	if _, err := os.Stat(filepath.Dir(captured.outDir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("temporary conversion directory was not removed: %v", err)
	}
}

func TestPDFBackendFailuresAreSanitizedAndCleanedUp(t *testing.T) {
	runnerCause := errors.New("secret runner error")
	for _, test := range []struct {
		name        string
		run         func(context.Context, string, []string, string, time.Duration) (string, string, int, error)
		want        error
		cause       error
		writeOutput func(string) error
	}{
		{
			name: "exit zero without output",
			run: func(context.Context, string, []string, string, time.Duration) (string, string, int, error) {
				return "", "", 0, nil
			},
			want: ErrPDFConvertFailed,
		},
		{
			name: "non PDF output",
			run: func(context.Context, string, []string, string, time.Duration) (string, string, int, error) {
				return "", "", 0, nil
			},
			writeOutput: func(out string) error {
				return os.WriteFile(filepath.Join(out, "input.pdf"), []byte("not a pdf"), 0o600)
			},
			want: ErrPDFConvertFailed,
		},
		{
			name: "zero page PDF",
			run: func(context.Context, string, []string, string, time.Duration) (string, string, int, error) {
				return "", "", 0, nil
			},
			writeOutput: func(out string) error { return os.WriteFile(filepath.Join(out, "input.pdf"), testPDFBytes(0), 0o600) },
			want:        ErrPDFConvertFailed,
		},
		{
			name: "nonzero exit",
			run: func(context.Context, string, []string, string, time.Duration) (string, string, int, error) {
				return "", "secret stderr with host path", 7, nil
			},
			want: ErrPDFConvertFailed,
		},
		{
			name: "runner error",
			run: func(context.Context, string, []string, string, time.Duration) (string, string, int, error) {
				return "", "secret stderr", 0, runnerCause
			},
			want:  ErrPDFConvertFailed,
			cause: runnerCause,
		},
		{
			name: "process start failure",
			run: func(context.Context, string, []string, string, time.Duration) (string, string, int, error) {
				return "", "", 0, exec.ErrNotFound
			},
			want:  ErrBackendUnavailable,
			cause: exec.ErrNotFound,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			executable := writePDFFakeExecutable(t)
			var outDir string
			runner := pdfFakeRunner{run: func(ctx context.Context, name string, args []string, workDir string, timeout time.Duration) (string, string, int, error) {
				for index, arg := range args {
					if arg == "--outdir" && index+1 < len(args) {
						outDir = args[index+1]
					}
				}
				if test.writeOutput != nil {
					if err := test.writeOutput(outDir); err != nil {
						t.Fatalf("write fake output: %v", err)
					}
				}
				return test.run(ctx, name, args, workDir, timeout)
			}}
			engine := NewEngine(Config{LibreOfficePath: executable, Runner: runner, IRPDFBackends: []IRPDFBackend{}})
			_, err := engine.Render(context.Background(), pdfTestRequest(t, ""), nil)
			if !errors.Is(err, test.want) {
				t.Fatalf("Render error = %v, want %v", err, test.want)
			}
			if test.cause != nil && !errors.Is(err, test.cause) {
				t.Fatalf("Render error lost runner cause: %v", err)
			}
			if outDir == "" {
				t.Fatal("runner did not receive --outdir")
			}
			if strings.Contains(err.Error(), outDir) || strings.Contains(err.Error(), "secret") {
				t.Fatalf("error leaked host details: %v", err)
			}
			if _, statErr := os.Stat(filepath.Dir(outDir)); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("temporary conversion directory was not removed: %v", statErr)
			}
		})
	}
}

func TestPDFBackendTimeoutAndParentCancellation(t *testing.T) {
	t.Run("backend timeout preserves cause", func(t *testing.T) {
		executable := writePDFFakeExecutable(t)
		runner := pdfFakeRunner{run: func(context.Context, string, []string, string, time.Duration) (string, string, int, error) {
			return "", "", 0, context.DeadlineExceeded
		}}
		engine := NewEngine(Config{LibreOfficePath: executable, Runner: runner, IRPDFBackends: []IRPDFBackend{}})
		_, err := engine.Render(context.Background(), pdfTestRequest(t, ""), nil)
		if !errors.Is(err, ErrPDFBackendTimeout) || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("timeout error lost sentinel/cause: %v", err)
		}
		var timeoutError *PDFBackendTimeoutError
		if !errors.As(err, &timeoutError) || !timeoutError.NonFatalTimeout() {
			t.Fatalf("timeout is not classified as non-fatal: %T %v", err, err)
		}
	})

	t.Run("parent cancellation is not downgraded", func(t *testing.T) {
		executable := writePDFFakeExecutable(t)
		ctx, cancel := context.WithCancel(context.Background())
		runner := pdfFakeRunner{run: func(context.Context, string, []string, string, time.Duration) (string, string, int, error) {
			cancel()
			return "", "", 0, context.Canceled
		}}
		engine := NewEngine(Config{LibreOfficePath: executable, Runner: runner, IRPDFBackends: []IRPDFBackend{}})
		_, err := engine.Render(ctx, pdfTestRequest(t, "docx"), nil)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Render error = %v, want context.Canceled", err)
		}
	})
}

func TestPDFFallbackDOCX(t *testing.T) {
	t.Run("no backend", func(t *testing.T) {
		engine := NewEngine(Config{PDFBackends: []PDFBackend{}})
		req := pdfTestRequest(t, "docx")
		if err := engine.ValidateInput(context.Background(), req); err != nil {
			t.Fatalf("fallback ValidateInput: %v", err)
		}
		output, err := engine.Render(context.Background(), req, nil)
		if err != nil {
			t.Fatalf("fallback Render: %v", err)
		}
		assertPDFFallback(t, output, "无可用 PDF 转换后端")
	})

	t.Run("conversion failure", func(t *testing.T) {
		executable := writePDFFakeExecutable(t)
		runner := pdfFakeRunner{run: func(context.Context, string, []string, string, time.Duration) (string, string, int, error) {
			return "", "", 7, nil
		}}
		engine := NewEngine(Config{LibreOfficePath: executable, Runner: runner, IRPDFBackends: []IRPDFBackend{}})
		output, err := engine.Render(context.Background(), pdfTestRequest(t, "docx"), nil)
		if err != nil {
			t.Fatalf("fallback Render: %v", err)
		}
		assertPDFFallback(t, output, "PDF 转换失败")
	})
	t.Run("conversion timeout", func(t *testing.T) {
		executable := writePDFFakeExecutable(t)
		runner := pdfFakeRunner{run: func(context.Context, string, []string, string, time.Duration) (string, string, int, error) {
			return "", "", 0, context.DeadlineExceeded
		}}
		engine := NewEngine(Config{LibreOfficePath: executable, Runner: runner, IRPDFBackends: []IRPDFBackend{}})
		output, err := engine.Render(context.Background(), pdfTestRequest(t, "docx"), nil)
		if err != nil {
			t.Fatalf("fallback Render: %v", err)
		}
		assertPDFFallback(t, output, "PDF 转换失败")
	})
}

func TestPDFBackendSelectionAndAvailabilityValidation(t *testing.T) {
	first := &pdfStubBackend{id: "first", available: false, supports: true}
	second := &pdfStubBackend{id: "second", available: true, supports: true, convert: func(_ context.Context, _, out string) (string, error) {
		path := filepath.Join(out, "input.pdf")
		return path, os.WriteFile(path, testPDFBytes(1), 0o600)
	}}
	engine := NewEngine(Config{PDFBackends: []PDFBackend{first, second}})
	output, err := engine.Render(context.Background(), pdfTestRequest(t, ""), nil)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if output.Report.BackendUsed != "second" || output.Report.Renderer != "second-pdf" {
		t.Fatalf("wrong backend selected: %+v", output.Report)
	}

	empty := NewEngine(Config{PDFBackends: []PDFBackend{}})
	if err := empty.ValidateInput(context.Background(), pdfTestRequest(t, "")); !errors.Is(err, ErrBackendUnavailable) {
		t.Fatalf("ValidateInput without backend = %v", err)
	}
	if _, err := empty.Render(context.Background(), pdfTestRequest(t, ""), nil); !errors.Is(err, ErrBackendUnavailable) {
		t.Fatalf("Render without backend = %v", err)
	}
	disabled := NewEngine(Config{Runner: pdfFakeRunner{}, PDFBackends: []PDFBackend{}, IRPDFBackends: []IRPDFBackend{}})
	if err := disabled.ValidateInput(context.Background(), pdfTestRequest(t, "")); !errors.Is(err, ErrBackendUnavailable) {
		t.Fatalf("explicit empty PDFBackends should disable auto assembly: %v", err)
	}
}

func TestPDFFileURLAndSnapDirectoryFailure(t *testing.T) {
	if got, want := pdfFileURL("C:/Users/Example/My Profile"), "file:///C:/Users/Example/My%20Profile"; got != want {
		t.Fatalf("pdfFileURL = %q, want %q", got, want)
	}

	backend := NewLibreOfficeBackend("", pdfFakeRunner{run: func(context.Context, string, []string, string, time.Duration) (string, string, int, error) {
		return "", "", 0, nil
	}})
	backend.probe = func(context.Context) (string, bool, error) { return "/snap/bin/libreoffice", true, nil }
	backend.userHomeDir = func() (string, error) { return "", errors.New("secret home failure") }
	engine := NewEngine(Config{PDFBackends: []PDFBackend{backend}})
	_, err := engine.Render(context.Background(), pdfTestRequest(t, ""), nil)
	if !errors.Is(err, ErrBackendUnavailable) {
		t.Fatalf("snap temp failure = %v", err)
	}
	if strings.Contains(err.Error(), "secret") {
		t.Fatalf("snap temp failure leaked host detail: %v", err)
	}
}

func TestLibreOfficeAvailabilityCache(t *testing.T) {
	backend := NewLibreOfficeBackend("", nil)
	now := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	backend.now = func() time.Time { return now }
	backend.validatePath = func(string) error { return nil }
	calls := 0
	backend.probe = func(context.Context) (string, bool, error) {
		calls++
		return "/fake/soffice", false, nil
	}
	if !backend.Available(context.Background()) || !backend.Available(context.Background()) {
		t.Fatal("backend should be available")
	}
	if calls != 1 {
		t.Fatalf("probe calls = %d, want 1", calls)
	}
	now = now.Add(pdfBackendCacheTTL + time.Second)
	if !backend.Available(context.Background()) || calls != 2 {
		t.Fatalf("cache did not expire: calls=%d", calls)
	}
}

func TestPDFContextCancellationBoundaries(t *testing.T) {
	t.Run("cancellation during availability probe", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		backend := &pdfStubBackend{id: "cancel", supports: true, availableFn: func(context.Context) bool {
			cancel()
			return false
		}}
		engine := NewEngine(Config{PDFBackends: []PDFBackend{backend}})
		if err := engine.ValidateInput(ctx, pdfTestRequest(t, "")); !errors.Is(err, context.Canceled) {
			t.Fatalf("ValidateInput error = %v, want context.Canceled", err)
		}
	})

	t.Run("cancellation after conversion before success", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		backend := &pdfStubBackend{id: "cancel", supports: true, available: true, convert: func(_ context.Context, _, out string) (string, error) {
			path := filepath.Join(out, "input.pdf")
			if err := os.WriteFile(path, testPDFBytes(1), 0o600); err != nil {
				t.Fatalf("write fake PDF: %v", err)
			}
			cancel()
			return path, nil
		}}
		engine := NewEngine(Config{PDFBackends: []PDFBackend{backend}})
		if output, err := engine.Render(ctx, pdfTestRequest(t, ""), nil); !errors.Is(err, context.Canceled) || output != nil {
			t.Fatalf("Render = (%v, %v), want nil/context.Canceled", output, err)
		}
	})
}

func TestPDFBackendReprobesAfterStartFailure(t *testing.T) {
	probeCalls := 0
	runnerCalls := 0
	var names []string
	backend := NewLibreOfficeBackend("", pdfFakeRunner{run: func(_ context.Context, name string, args []string, _ string, _ time.Duration) (string, string, int, error) {
		runnerCalls++
		names = append(names, name)
		if runnerCalls == 1 {
			return "", "", 0, exec.ErrNotFound
		}
		outDir := ""
		for index, arg := range args {
			if arg == "--outdir" && index+1 < len(args) {
				outDir = args[index+1]
			}
		}
		if err := os.WriteFile(filepath.Join(outDir, "input.pdf"), testPDFBytes(1), 0o600); err != nil {
			t.Fatalf("write fake PDF: %v", err)
		}
		return "", "", 0, nil
	}})
	backend.probe = func(context.Context) (string, bool, error) {
		probeCalls++
		if probeCalls == 1 {
			return "/first/soffice", false, nil
		}
		return "/second/soffice", false, nil
	}
	backend.validatePath = func(string) error { return nil }
	engine := NewEngine(Config{PDFBackends: []PDFBackend{backend}})
	output, err := engine.Render(context.Background(), pdfTestRequest(t, ""), nil)
	if err != nil {
		t.Fatalf("Render after reprobe: %v", err)
	}
	if output.Format != FormatPDF || probeCalls != 2 || runnerCalls != 2 || !reflect.DeepEqual(names, []string{"/first/soffice", "/second/soffice"}) {
		t.Fatalf("unexpected retry: format=%s probes=%d runs=%d names=%v", output.Format, probeCalls, runnerCalls, names)
	}
}

func TestLibreOfficeCacheRevalidatesExecutable(t *testing.T) {
	backend := NewLibreOfficeBackend("", nil)
	backend.now = func() time.Time { return time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC) }
	probeCalls := 0
	backend.probe = func(context.Context) (string, bool, error) {
		probeCalls++
		return "/fake/soffice", false, nil
	}
	backend.validatePath = func(string) error { return nil }
	if !backend.Available(context.Background()) {
		t.Fatal("initial availability failed")
	}
	backend.validatePath = func(string) error { return errors.New("missing executable") }
	if !backend.Available(context.Background()) {
		t.Fatal("availability should recover after reprobe")
	}
	if probeCalls != 2 {
		t.Fatalf("probe calls = %d, want 2", probeCalls)
	}
}

func TestLibreOfficePathCandidatesIncludeLinuxCommand(t *testing.T) {
	linux := libreOfficePathCandidates("linux")
	found := false
	for _, candidate := range linux {
		if candidate == "libreoffice" {
			found = true
		}
	}
	if !found {
		t.Fatalf("Linux candidates missing libreoffice: %v", linux)
	}
	for _, candidate := range libreOfficePathCandidates("windows") {
		if candidate == "libreoffice" {
			t.Fatalf("Windows candidates should not include libreoffice: %v", candidate)
		}
	}
}

func pdfTestRequest(t *testing.T, fallback string) RenderRequest {
	t.Helper()
	document := DocumentIR{SchemaVersion: 1, Blocks: []Block{{Type: "paragraph", Text: "PDF 测试正文"}}}
	raw, err := json.Marshal(document)
	if err != nil {
		t.Fatalf("marshal document: %v", err)
	}
	return RenderRequest{Format: FormatPDF, RawDocument: raw, FallbackFormat: Format(fallback)}
}

func assertPDFFallback(t *testing.T, output *Output, reason string) {
	t.Helper()
	if output.Format != FormatDOCX || !bytes.HasPrefix(output.Bytes, []byte("PK")) {
		t.Fatalf("fallback is not DOCX: format=%s", output.Format)
	}
	if output.Report.RequestedFormat != "pdf" || output.Report.ActualFormat != "docx" || !output.Report.Degraded || output.Report.BackendUsed != "" {
		t.Fatalf("unexpected fallback report: %+v", output.Report)
	}
	if len(output.Report.Warnings) == 0 || output.Report.Warnings[0].Code != "pdf_fallback" || !strings.Contains(output.Report.Warnings[0].Message, reason) {
		t.Fatalf("fallback warning missing or not first: %+v", output.Report.Warnings)
	}
}

func writePDFFakeExecutable(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "soffice.exe")
	if err := os.WriteFile(path, []byte("fake"), 0o600); err != nil {
		t.Fatalf("write fake executable: %v", err)
	}
	if err := os.Chmod(path, 0o700); err != nil {
		t.Fatalf("chmod fake executable: %v", err)
	}
	return path
}

func testPDFBytes(pages int) []byte {
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
	}
	kids := make([]string, 0, pages)
	for index := 0; index < pages; index++ {
		pageObject := len(objects) + 1
		kids = append(kids, fmt.Sprintf("%d 0 R", pageObject))
		objects = append(objects, "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] >>")
	}
	objects = append(objects, fmt.Sprintf("<< /Type /Pages /Count %d /Kids [%s] >>", pages, strings.Join(kids, " ")))
	// Page objects above refer to object 2; move the Pages object to slot 2 and shift pages.
	objects[1] = fmt.Sprintf("<< /Type /Pages /Count %d /Kids [%s] >>", pages, func() string {
		references := make([]string, 0, pages)
		for index := 0; index < pages; index++ {
			references = append(references, fmt.Sprintf("%d 0 R", index+3))
		}
		return strings.Join(references, " ")
	}())
	var buffer bytes.Buffer
	buffer.WriteString("%PDF-1.4\n")
	offsets := make([]int, 0, len(objects)+1)
	for index, object := range objects {
		offsets = append(offsets, buffer.Len())
		fmt.Fprintf(&buffer, "%d 0 obj\n%s\nendobj\n", index+1, object)
	}
	xrefOffset := buffer.Len()
	fmt.Fprintf(&buffer, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, offset := range offsets {
		fmt.Fprintf(&buffer, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&buffer, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, xrefOffset)
	return buffer.Bytes()
}
