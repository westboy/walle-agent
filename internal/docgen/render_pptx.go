package docgen

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

func (e *Engine) renderPPTX(ctx context.Context, req RenderRequest, prepared *preparedRequest, values map[string]Asset) (*Output, error) {
	backend, err := e.availablePPTXBackend(ctx)
	if err != nil {
		return nil, err
	}
	if backend == nil {
		return nil, fmt.Errorf("%w: 当前环境未检测到 Python python-pptx，无法生成 PPTX", ErrBackendUnavailable)
	}
	workDir, err := os.MkdirTemp("", "walle-pptx-*")
	if err != nil {
		return nil, fmt.Errorf("%w: 无法创建 PPTX 临时目录", ErrBackendUnavailable)
	}
	defer func() { _ = os.RemoveAll(workDir) }()
	for _, name := range []string{"in", "out"} {
		if err := os.Mkdir(filepath.Join(workDir, name), 0o700); err != nil {
			return nil, fmt.Errorf("%w: 无法创建 PPTX 临时目录", ErrBackendUnavailable)
		}
	}
	outPath, warnings, err := backend.Convert(ctx, req, prepared.deck, values, filepath.Join(workDir, "out"))
	if err != nil {
		if ctxErr := checkContext(ctx); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, err
	}
	data, err := readPPTXOutput(outPath)
	if err != nil {
		return nil, err
	}
	if err := inspectPPTXContext(ctx, data, len(prepared.deck.Slides)); err != nil {
		return nil, renderError("PPTX 自验失败", err)
	}
	if err := checkContext(ctx); err != nil {
		return nil, err
	}
	return &Output{
		Bytes:  data,
		Format: FormatPPTX,
		Report: Report{
			RequestedFormat: string(FormatPPTX), ActualFormat: string(FormatPPTX),
			Renderer: backend.ID() + "-pptx", BackendUsed: backend.ID(),
			Stats: map[string]int{"slides": len(prepared.deck.Slides)}, Warnings: warnings,
		},
	}, nil
}

func readPPTXOutput(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: PPTX 产物缺失或不是常规文件", ErrPPTXConvertFailed)
	}
	if info.Size() <= 0 || info.Size() > MaxOutputBytes {
		return nil, fmt.Errorf("%w: PPTX 产物大小无效", ErrPPTXConvertFailed)
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("%w: 无法读取 PPTX 产物", ErrPPTXConvertFailed)
	}
	data, readErr := io.ReadAll(io.LimitReader(file, MaxOutputBytes+1))
	closeErr := file.Close()
	if readErr != nil {
		return nil, fmt.Errorf("%w: 无法读取 PPTX 产物", ErrPPTXConvertFailed)
	}
	if closeErr != nil {
		return nil, fmt.Errorf("%w: 无法关闭 PPTX 产物", ErrPPTXConvertFailed)
	}
	if len(data) == 0 || len(data) > MaxOutputBytes {
		return nil, fmt.Errorf("%w: PPTX 产物大小无效", ErrPPTXConvertFailed)
	}
	return data, nil
}
