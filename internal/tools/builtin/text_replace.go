package builtin

import (
	"errors"
	"strings"
)

var (
	errOldTextEmpty     = errors.New("oldText 不能为空")
	errOldTextNotFound  = errors.New("原文未匹配")
	errOldTextAmbiguous = errors.New("原文匹配多处")
)

type textMatch struct {
	start, end int
}

func replaceUniqueText(text, oldText, newText string) (string, bool, error) {
	if oldText == "" {
		return "", false, errOldTextEmpty
	}
	normalizedText, offsets := normalizeCRLFWithOffsets(text)
	normalizedOld := normalizeCRLF(oldText)
	if len(normalizedOld) > len(normalizedText) {
		return "", false, errOldTextNotFound
	}
	var matches []textMatch
	for search := 0; search <= len(normalizedText)-len(normalizedOld); {
		pos := strings.Index(normalizedText[search:], normalizedOld)
		if pos < 0 {
			break
		}
		pos += search
		start, end := offsets[pos], offsets[pos+len(normalizedOld)]
		if !splitsCRLF(text, start) && !splitsCRLF(text, end) {
			match := textMatch{start: start, end: end}
			if len(matches) == 0 || matches[len(matches)-1] != match {
				matches = append(matches, match)
				if len(matches) > 1 {
					return "", false, errOldTextAmbiguous
				}
			}
		}
		search = pos + 1
	}
	if len(matches) == 0 {
		return "", false, errOldTextNotFound
	}
	match := matches[0]
	matched := text[match.start:match.end]
	replacement := replacementWithLineEnding(newText, matched, text)
	return text[:match.start] + replacement + text[match.end:], matched != oldText, nil
}

func normalizeCRLF(text string) string {
	return strings.ReplaceAll(text, "\r\n", "\n")
}

func normalizeCRLFWithOffsets(text string) (string, []int) {
	var normalized strings.Builder
	normalized.Grow(len(text))
	offsets := make([]int, 0, len(text)+1)
	for i := 0; i < len(text); {
		if text[i] == '\r' && i+1 < len(text) && text[i+1] == '\n' {
			normalized.WriteByte('\n')
			offsets = append(offsets, i)
			i += 2
			continue
		}
		normalized.WriteByte(text[i])
		offsets = append(offsets, i)
		i++
	}
	offsets = append(offsets, len(text))
	return normalized.String(), offsets
}

func splitsCRLF(text string, offset int) bool {
	return offset > 0 && offset < len(text) && text[offset-1] == '\r' && text[offset] == '\n'
}

func replacementWithLineEnding(newText, matched, whole string) string {
	ending := dominantLineEnding(matched)
	if ending == "" {
		ending = dominantLineEnding(whole)
	}
	if ending == "" {
		return newText
	}
	normalized := normalizeCRLF(newText)
	if ending == "\r\n" {
		return strings.ReplaceAll(normalized, "\n", "\r\n")
	}
	return normalized
}

func dominantLineEnding(text string) string {
	first := ""
	lf, crlf := 0, 0
	for i := 0; i < len(text); i++ {
		if text[i] == '\r' && i+1 < len(text) && text[i+1] == '\n' {
			if first == "" {
				first = "\r\n"
			}
			crlf++
			i++
		} else if text[i] == '\n' {
			if first == "" {
				first = "\n"
			}
			lf++
		}
	}
	if crlf > lf {
		return "\r\n"
	}
	if lf > crlf {
		return "\n"
	}
	return first
}
