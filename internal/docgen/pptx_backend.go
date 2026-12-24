package docgen

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"os/exec"
	"path/filepath"
)

const pythonPPTXModule = "pptx"

//go:embed scripts/pptx_backend.py
var pythonPPTXScript []byte

// PPTXBackend 将独立 DeckIR 渲染为演示文稿；产物在返回给调用方前必须完成结构自验。
type PPTXBackend interface {
	ID() string
	Available(context.Context) bool
	Convert(context.Context, RenderRequest, *DeckIR, map[string]Asset, string) (string, []Issue, error)
}

// PythonPPTXBackend 通过受管 Python 运行时调用 python-pptx，不拼接 shell，也不执行工作区脚本。
type PythonPPTXBackend struct {
	runtime *PythonRuntime
}

// NewPythonPPTXBackend 构造可选后端；Python 与模块探测统一复用 PythonRuntime。
func NewPythonPPTXBackend(pathOverride string, runner CommandRunner) *PythonPPTXBackend {
	return &PythonPPTXBackend{runtime: NewPythonRuntime(pathOverride, runner)}
}

// ID 返回稳定的后端标识，供渲染报告记录实际生产者。
func (b *PythonPPTXBackend) ID() string { return "python-pptx" }

// Available 只探测 Python 与 pptx 模块，不创建临时目录或演示文稿。
func (b *PythonPPTXBackend) Available(ctx context.Context) bool {
	return b != nil && b.runtime != nil && b.runtime.Available(ctx, pythonPPTXModule)
}

type pptxRenderInput struct {
	Deck   DeckIR            `json:"deck"`
	Assets map[string]string `json:"assets,omitempty"`
}

// Convert 在隔离临时目录中写入内嵌脚本、Deck JSON 与图片，执行后重新打开 ZIP 自验。
// 所有失败只返回固定类别；运行时 stderr、宿主路径与素材内容不会进入错误文本。
func (b *PythonPPTXBackend) Convert(ctx context.Context, req RenderRequest, deck *DeckIR, assets map[string]Asset, outDir string) (string, []Issue, error) {
	if err := checkContext(ctx); err != nil {
		return "", nil, err
	}
	if issues := ValidateDeck(deck); len(issues) > 0 {
		return "", issues, validationError(issues...)
	}
	if req.Format != FormatPPTX {
		issues := []Issue{{Path: "format", Code: "unsupported", Message: "PPTX 后端只接受 format=pptx"}}
		return "", issues, validationError(issues...)
	}
	if b == nil || b.runtime == nil {
		return "", nil, newPPTXBackendFailure("runtime_unavailable", 0, false, nil)
	}
	refs := deckImageRefs(deck)
	issues, err := validatePPTXAssets(deck, assets, refs)
	if err != nil {
		return "", issues, err
	}
	if len(outDir) > 0 {
		if err := os.MkdirAll(outDir, 0o700); err != nil {
			return "", nil, newPPTXBackendFailure("output_directory_unavailable", 0, false, err)
		}
	}
	outputDir := outDir
	if outputDir == "" {
		outputDir, err = os.MkdirTemp("", "walle-pptx-output-*")
		if err != nil {
			return "", nil, newPPTXBackendFailure("output_directory_unavailable", 0, false, err)
		}
	}
	workDir, err := os.MkdirTemp("", "walle-pptx-*")
	if err != nil {
		return "", nil, newPPTXBackendFailure("temporary_directory_unavailable", 0, false, err)
	}
	defer func() { _ = os.RemoveAll(workDir) }()

	assetDir := filepath.Join(workDir, "assets")
	if err := os.MkdirAll(assetDir, 0o700); err != nil {
		return "", nil, newPPTXBackendFailure("asset_staging_failed", 0, false, err)
	}
	stagedAssets := make(map[string]string, len(refs))
	for index, ref := range refs {
		name := fmt.Sprintf("image-%03d%s", index, filepath.Ext(ref))
		stagedAssets[ref] = filepath.ToSlash(filepath.Join("assets", name))
		if err := os.WriteFile(filepath.Join(assetDir, name), assets[ref].Bytes, 0o600); err != nil {
			return "", nil, newPPTXBackendFailure("asset_staging_failed", 0, false, err)
		}
	}
	input, err := json.Marshal(pptxRenderInput{Deck: *normalizeDeckForRender(deck), Assets: stagedAssets})
	if err != nil {
		return "", nil, newPPTXBackendFailure("input_serialization_failed", 0, false, err)
	}
	scriptPath := filepath.Join(workDir, "pptx_backend.py")
	inputPath := filepath.Join(workDir, "deck.json")
	outputPath := filepath.Join(outputDir, "output.pptx")
	if err := os.WriteFile(scriptPath, pythonPPTXScript, 0o600); err != nil {
		return "", nil, newPPTXBackendFailure("script_staging_failed", 0, false, err)
	}
	if err := os.WriteFile(inputPath, input, 0o600); err != nil {
		return "", nil, newPPTXBackendFailure("input_staging_failed", 0, false, err)
	}
	if err := checkContext(ctx); err != nil {
		return "", nil, err
	}
	_, _, exitCode, runErr := b.runtime.Run(ctx, pythonPPTXModule, scriptPath, inputPath, outputPath)
	if err := checkContext(ctx); err != nil {
		return "", nil, err
	}
	if runErr != nil {
		if errors.Is(runErr, context.DeadlineExceeded) {
			return "", nil, &PPTXBackendTimeoutError{Cause: runErr}
		}
		category := "runner_failed"
		backendUnavailable := errors.Is(runErr, exec.ErrNotFound) || (exitCode == 0 && errors.Is(runErr, ErrBackendUnavailable))
		if exitCode != 0 {
			category = "python_failed"
			backendUnavailable = false
		} else if backendUnavailable {
			category = "python_unavailable"
		}
		return "", nil, newPPTXBackendFailure(category, exitCode, backendUnavailable, runErr)
	}
	if exitCode != 0 {
		return "", nil, newPPTXBackendFailure("python_failed", exitCode, false, nil)
	}
	data, err := readPPTXOutput(outputPath)
	if err != nil {
		return "", nil, newPPTXBackendFailure("output_unavailable", 0, false, err)
	}
	if err := inspectPPTXContext(ctx, data, len(deck.Slides)); err != nil {
		return "", nil, newPPTXBackendFailure("invalid_output", 0, false, err)
	}
	if err := checkContext(ctx); err != nil {
		return "", nil, err
	}
	return outputPath, nil, nil
}

func normalizeDeckForRender(deck *DeckIR) *DeckIR {
	if deck == nil {
		return nil
	}
	normalized := *deck
	normalized.Slides = make([]DeckSlide, len(deck.Slides))
	for slideIndex, slide := range deck.Slides {
		normalized.Slides[slideIndex] = slide
		if len(slide.Placeholders) == 0 {
			continue
		}
		placeholders := make(map[string]DeckPlaceholder, len(slide.Placeholders))
		for key, placeholder := range slide.Placeholders {
			if placeholder.ImagePath != "" {
				placeholder.ImagePath = normalizeAssetPath(placeholder.ImagePath)
			}
			placeholders[key] = placeholder
		}
		normalized.Slides[slideIndex].Placeholders = placeholders
	}
	return &normalized
}

func validatePPTXAssets(deck *DeckIR, assets map[string]Asset, refs []string) ([]Issue, error) {
	issuePaths := make(map[string]string)
	for slideIndex, slide := range deck.Slides {
		for key, placeholder := range slide.Placeholders {
			if placeholder.ImagePath != "" {
				issuePaths[normalizeAssetPath(placeholder.ImagePath)] = fmt.Sprintf("deck.slides[%d].placeholders.%s.imagePath", slideIndex, key)
			}
		}
	}
	var issues []Issue
	for _, ref := range refs {
		asset, exists := assets[ref]
		if !exists || len(asset.Bytes) == 0 {
			issues = append(issues, Issue{Path: issuePaths[ref], Code: "missing_field", Message: "缺少渲染所需图片素材"})
			continue
		}
		if len(asset.Bytes) > MaxImageBytes {
			issues = append(issues, Issue{Path: issuePaths[ref], Code: "too_large", Message: "单张图片超过 10 MiB"})
			continue
		}
		config, format, err := image.DecodeConfig(bytes.NewReader(asset.Bytes))
		if err != nil || (format != "png" && format != "jpeg") {
			issues = append(issues, Issue{Path: issuePaths[ref], Code: "invalid_asset", Message: "图片必须是有效的 PNG/JPEG"})
			continue
		}
		if config.Width <= 0 || config.Height <= 0 || int64(config.Width)*int64(config.Height) > MaxImagePixels {
			issues = append(issues, Issue{Path: issuePaths[ref], Code: "too_large", Message: "图片像素超过 2,000 万上限"})
			continue
		}
		if _, _, err := image.Decode(bytes.NewReader(asset.Bytes)); err != nil {
			issues = append(issues, Issue{Path: issuePaths[ref], Code: "invalid_asset", Message: "图片内容损坏或截断"})
			continue
		}
	}
	if len(issues) > 0 {
		return issues, validationError(issues...)
	}
	return nil, nil
}

// pptxBackendFailure 保留可判定根因，但对外只暴露固定类别与数值退出码。
type pptxBackendFailure struct {
	category           string
	exitCode           int
	cause              error
	backendUnavailable bool
}

func newPPTXBackendFailure(category string, exitCode int, backendUnavailable bool, cause error) error {
	return &pptxBackendFailure{category: category, exitCode: exitCode, cause: cause, backendUnavailable: backendUnavailable}
}

func (e *pptxBackendFailure) Error() string {
	if e == nil {
		return ErrRenderFailed.Error()
	}
	sentinel := ErrRenderFailed
	if e.backendUnavailable {
		sentinel = ErrBackendUnavailable
	}
	message := fmt.Sprintf("%s: %s", sentinel, e.category)
	if e.exitCode > 0 {
		message += fmt.Sprintf(" (exit_code=%d)", e.exitCode)
	}
	return message
}

func (e *pptxBackendFailure) Unwrap() []error {
	if e == nil {
		return []error{ErrRenderFailed}
	}
	result := []error{ErrRenderFailed}
	if e.backendUnavailable {
		result = append(result, ErrBackendUnavailable)
	}
	if e.cause != nil {
		result = append(result, e.cause)
	}
	return result
}

var _ PPTXBackend = (*PythonPPTXBackend)(nil)
