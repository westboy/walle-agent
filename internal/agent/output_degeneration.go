package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	outputDegenerationLongUnitMinRunes   = 24
	outputDegenerationMediumUnitMinRunes = 12
	outputDegenerationShortUnitMinRunes  = 6
	outputDegenerationMaxUnitRunes       = 1024
	outputDegenerationPeriodicMinRunes   = 32
	outputDegenerationPeriodicCheckEvery = 8
)

// outputDegenerationStats 只包含可安全记录的重复摘要，不保存模型正文。
type outputDegenerationStats struct {
	RepeatCount   int
	UnitRunes     int
	ObservedBytes int
	PatternHash   string
}

// outputDegenerationError 保留 no_progress 业务分类，同时提供纯文本复读的诊断摘要。
type outputDegenerationError struct {
	stats outputDegenerationStats
}

func (e *outputDegenerationError) Error() string { return errNoProgress.Error() }
func (e *outputDegenerationError) Unwrap() error { return errNoProgress }

type outputLineMode uint8

const (
	outputLineUndecided outputLineMode = iota
	outputLineProse
	outputLineSkip
)

// outputDegenerationGuard 按单个模型输出增量检查自然语言正文。
// 代码围栏、缩进代码、表格和列表不参与重复计数，避免把合法结构化输出误判为复读。
type outputDegenerationGuard struct {
	observedBytes int

	lineMode outputLineMode
	prefix   []rune

	inFence       bool
	fenceMarker   rune
	fenceLen      int
	fenceCloseSet bool
	fenceCloseN   int
	fenceCloseOK  bool

	sentence      strings.Builder
	sentenceRunes int
	pendingDot    bool

	lastUnit    string
	repeatCount int
}

func newOutputDegenerationGuard() *outputDegenerationGuard {
	guard := &outputDegenerationGuard{}
	guard.reset()
	return guard
}

func (g *outputDegenerationGuard) reset() {
	*g = outputDegenerationGuard{}
}

// Observe 接收一个助手正文分片；返回错误后调用方必须停止读取上游流。
func (g *outputDegenerationGuard) Observe(text string) error {
	g.observedBytes += len(text)
	for _, r := range text {
		if g.inFence {
			g.observeFenceRune(r)
			if r == '\n' {
				if g.fenceCloseSet && g.fenceCloseOK && g.fenceCloseN >= g.fenceLen {
					g.inFence = false
				}
				g.resetLine()
			}
			continue
		}

		if r == '\n' {
			if g.lineMode == outputLineUndecided {
				g.decideLine(true)
			}
			if g.lineMode == outputLineProse {
				if err := g.consumePrefix(); err != nil {
					return err
				}
				if err := g.finishUnit(); err != nil {
					return err
				}
			}
			g.resetLine()
			continue
		}

		if g.lineMode == outputLineSkip {
			continue
		}
		if g.lineMode == outputLineUndecided {
			g.prefix = append(g.prefix, r)
			if !g.decideLine(false) {
				continue
			}
			if err := g.consumePrefix(); err != nil {
				return err
			}
			continue
		}
		if err := g.feedProse(r); err != nil {
			return err
		}
	}
	return nil
}

// Finish 处理流结束时仍未遇到句号或换行的最后一段正文。
func (g *outputDegenerationGuard) Finish() error {
	if g.lineMode == outputLineUndecided {
		g.decideLine(true)
	}
	if g.lineMode == outputLineProse {
		if err := g.consumePrefix(); err != nil {
			return err
		}
		return g.finishUnit()
	}
	return nil
}

func (g *outputDegenerationGuard) consumePrefix() error {
	if g.lineMode == outputLineProse {
		for _, prefixRune := range g.prefix {
			if err := g.feedProse(prefixRune); err != nil {
				return err
			}
		}
	}
	g.prefix = nil
	return nil
}

func (g *outputDegenerationGuard) resetLine() {
	g.lineMode = outputLineUndecided
	g.prefix = nil
	g.fenceCloseSet = false
	g.fenceCloseN = 0
	g.fenceCloseOK = false
}

func (g *outputDegenerationGuard) decideLine(complete bool) bool {
	if g.lineMode != outputLineUndecided {
		return true
	}

	leadingSpaces := 0
	for leadingSpaces < len(g.prefix) && g.prefix[leadingSpaces] == ' ' {
		leadingSpaces++
	}
	if leadingSpaces >= 4 {
		g.lineMode = outputLineSkip
		return true
	}
	if leadingSpaces == len(g.prefix) {
		if complete {
			g.lineMode = outputLineSkip
			return true
		}
		return false
	}

	first := g.prefix[leadingSpaces]
	if first == '\t' {
		g.lineMode = outputLineSkip
		return true
	}

	switch first {
	case '`', '~':
		markerCount := 0
		for leadingSpaces+markerCount < len(g.prefix) && g.prefix[leadingSpaces+markerCount] == first {
			markerCount++
		}
		if markerCount >= 3 {
			g.inFence = true
			g.fenceMarker = first
			g.fenceLen = markerCount
			g.lineMode = outputLineSkip
			return true
		}
		if !complete && markerCount < 3 && leadingSpaces+markerCount == len(g.prefix) {
			return false
		}
	case '|':
		g.lineMode = outputLineSkip
		return true
	case '-', '*', '+':
		if leadingSpaces+1 == len(g.prefix) && !complete {
			return false
		}
		if leadingSpaces+1 < len(g.prefix) {
			next := g.prefix[leadingSpaces+1]
			if next == ' ' || next == '\t' || next == '[' || next == first {
				g.lineMode = outputLineSkip
				return true
			}
		}
	default:
		if unicode.IsDigit(first) {
			index := leadingSpaces
			for index < len(g.prefix) && unicode.IsDigit(g.prefix[index]) {
				index++
			}
			if index == len(g.prefix) && !complete {
				if index-leadingSpaces < 8 {
					return false
				}
			} else if index < len(g.prefix) && (g.prefix[index] == '.' || g.prefix[index] == ')') {
				if index+1 == len(g.prefix) && !complete {
					return false
				}
				if index+1 < len(g.prefix) && unicode.IsSpace(g.prefix[index+1]) {
					g.lineMode = outputLineSkip
					return true
				}
			}
		}
	}

	if !complete && len(g.prefix) < 8 {
		return false
	}
	g.lineMode = outputLineProse
	return true
}

func (g *outputDegenerationGuard) observeFenceRune(r rune) {
	if r == '\n' || r == '\r' {
		return
	}
	if !g.fenceCloseSet {
		if r == ' ' {
			return
		}
		g.fenceCloseSet = true
		g.fenceCloseOK = true
	}
	if !g.fenceCloseOK {
		return
	}
	if r == g.fenceMarker {
		g.fenceCloseN++
		return
	}
	if r == ' ' || r == '\t' {
		return
	}
	g.fenceCloseOK = false
}

func (g *outputDegenerationGuard) feedProse(r rune) error {
	if r == '\r' {
		return nil
	}
	if g.pendingDot {
		g.pendingDot = false
		if unicode.IsSpace(r) {
			return g.finishUnit()
		}
	}

	g.sentence.WriteRune(r)
	g.sentenceRunes++
	if r == '。' || r == '！' || r == '？' || r == '!' || r == '?' || r == '；' || r == ';' {
		return g.finishUnit()
	}
	if r == '.' {
		g.pendingDot = true
	}
	if g.sentenceRunes >= outputDegenerationMaxUnitRunes {
		return g.finishUnit()
	}
	if g.sentenceRunes >= outputDegenerationPeriodicMinRunes && g.sentenceRunes%outputDegenerationPeriodicCheckEvery == 0 {
		return g.checkPeriodicCurrent()
	}
	return nil
}

func (g *outputDegenerationGuard) finishUnit() error {
	if g.sentenceRunes == 0 {
		g.pendingDot = false
		return nil
	}
	raw := g.sentence.String()
	g.sentence.Reset()
	g.sentenceRunes = 0
	g.pendingDot = false

	normalized, ok := normalizeOutputDegenerationUnit(raw)
	if !ok {
		g.lastUnit = ""
		g.repeatCount = 0
		return nil
	}
	unitRunes := utf8.RuneCountInString(normalized)
	if unitRunes < outputDegenerationShortUnitMinRunes {
		g.lastUnit = ""
		g.repeatCount = 0
		return nil
	}

	if normalized == g.lastUnit {
		g.repeatCount++
	} else {
		g.lastUnit = normalized
		g.repeatCount = 1
	}
	if g.repeatCount >= outputDegenerationRepeatThreshold(unitRunes) {
		return g.trigger(normalized, g.repeatCount, unitRunes)
	}
	return nil
}

func (g *outputDegenerationGuard) checkPeriodicCurrent() error {
	normalized, ok := normalizeOutputDegenerationUnit(g.sentence.String())
	if !ok {
		return nil
	}
	pattern, repeats, ok := repeatedOutputDegenerationPattern(normalized)
	if !ok {
		return nil
	}
	return g.trigger(pattern, repeats, utf8.RuneCountInString(pattern))
}

func (g *outputDegenerationGuard) trigger(pattern string, repeats, unitRunes int) error {
	sum := sha256.Sum256([]byte(pattern))
	return &outputDegenerationError{stats: outputDegenerationStats{
		RepeatCount:   repeats,
		UnitRunes:     unitRunes,
		ObservedBytes: g.observedBytes,
		PatternHash:   hex.EncodeToString(sum[:8]),
	}}
}

func outputDegenerationRepeatThreshold(unitRunes int) int {
	switch {
	case unitRunes >= outputDegenerationLongUnitMinRunes:
		return 3
	case unitRunes >= outputDegenerationMediumUnitMinRunes:
		return 4
	default:
		return 6
	}
}

func repeatedOutputDegenerationPattern(normalized string) (string, int, bool) {
	runes := []rune(normalized)
	for size := outputDegenerationShortUnitMinRunes; size <= len(runes)/2; size++ {
		if len(runes)%size != 0 {
			continue
		}
		repeats := len(runes) / size
		if repeats < outputDegenerationRepeatThreshold(size) {
			continue
		}
		pattern := string(runes[:size])
		if strings.Repeat(pattern, repeats) == normalized {
			return pattern, repeats, true
		}
	}
	return "", 0, false
}

func normalizeOutputDegenerationUnit(value string) (string, bool) {
	var normalized strings.Builder
	inInlineCode := false
	for _, r := range value {
		if r == '`' {
			inInlineCode = !inInlineCode
			continue
		}
		if inInlineCode {
			continue
		}
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			normalized.WriteRune(unicode.ToLower(r))
		}
	}
	if inInlineCode || normalized.Len() == 0 {
		return "", false
	}
	return normalized.String(), true
}

var _ error = (*outputDegenerationError)(nil)
