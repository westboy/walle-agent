package agent

import (
	"errors"
	"strings"
	"testing"
)

func TestOutputDegenerationGuardStopsRepeatedProse(t *testing.T) {
	sentence := "这是一个足够长的模型回复句子，用于验证重复输出会被及时阻止。"
	chunks := []string{sentence, " ", sentence + "\n", sentence + "\n", "这句话不应该继续接收"}
	guard := newOutputDegenerationGuard()
	var got *outputDegenerationError
	var observed string
	triggeredAt := -1
	for index, chunk := range chunks {
		observed += chunk
		if err := guard.Observe(chunk); err != nil {
			if !errors.As(err, &got) {
				t.Fatalf("error type = %T, want outputDegenerationError", err)
			}
			triggeredAt = index
			break
		}
	}
	if got == nil {
		t.Fatal("repeated prose did not trigger output degeneration guard")
	}
	if !errors.Is(got, errNoProgress) {
		t.Fatalf("error must preserve no_progress classification: %v", got)
	}
	if got.Error() != errNoProgress.Error() {
		t.Fatalf("user-visible error = %q, want %q", got.Error(), errNoProgress.Error())
	}
	if got.stats.RepeatCount != 3 || got.stats.UnitRunes < 24 || got.stats.PatternHash == "" {
		t.Fatalf("stats = %+v", got.stats)
	}
	if triggeredAt != len(chunks)-2 {
		t.Fatalf("triggered chunk = %d, want %d", triggeredAt, len(chunks)-2)
	}
	if got.stats.ObservedBytes != len(observed) {
		t.Fatalf("observed bytes = %d, want %d", got.stats.ObservedBytes, len(observed))
	}
}

func TestOutputDegenerationGuardNormalizesCaseWhitespaceAndPunctuation(t *testing.T) {
	guard := newOutputDegenerationGuard()
	variants := []string{
		"This is a sufficiently long English sentence for repetition detection.\n",
		"this is a sufficiently long english sentence for repetition detection!\n",
		"THIS IS A SUFFICIENTLY LONG ENGLISH SENTENCE FOR REPETITION DETECTION?\n",
	}
	for _, value := range variants {
		if err := guard.Observe(value); err != nil {
			if !errors.Is(err, errNoProgress) {
				t.Fatalf("unexpected error: %v", err)
			}
			return
		}
	}
	t.Fatal("normalized repeated prose did not trigger")
}

func TestOutputDegenerationGuardResetsAfterChangedProse(t *testing.T) {
	first := "这是第一个足够长的回复句子，用来验证内容变化会重置重复计数。"
	second := "这是第二个足够长的回复句子，用来确认不同内容不会误触发停止。"
	guard := newOutputDegenerationGuard()
	for _, value := range []string{first, first, second, first, first} {
		if err := guard.Observe(value); err != nil {
			t.Fatalf("changed prose must reset repetition count: %v", err)
		}
	}
}

func TestOutputDegenerationGuardSkipsStructuredContent(t *testing.T) {
	sentence := "这是结构化内容中的长句，不应该被当作自然语言复读。"
	cases := []struct {
		name  string
		value string
	}{
		{name: "fenced code", value: "```text\n" + strings.Repeat(sentence+"\n", 6) + "```\n"},
		{name: "indented code", value: strings.Repeat("    "+sentence+"\n", 6)},
		{name: "table", value: strings.Repeat("| "+sentence+" | value |\n", 6)},
		{name: "bullet list", value: strings.Repeat("- "+sentence+"\n", 6)},
		{name: "numbered list", value: strings.Repeat("1. "+sentence+"\n", 6)},
		{name: "inline code", value: strings.Repeat("`"+sentence+"`\n", 6)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			guard := newOutputDegenerationGuard()
			if err := guard.Observe(tc.value); err != nil {
				t.Fatalf("structured content triggered degeneration guard: %v", err)
			}
		})
	}
}

func TestOutputDegenerationGuardStopsRepeatedShortPhraseWithoutPunctuation(t *testing.T) {
	guard := newOutputDegenerationGuard()
	if err := guard.Observe(strings.Repeat("今天是什么日子", 8)); err == nil || !errors.Is(err, errNoProgress) {
		t.Fatalf("periodic short phrase error = %v", err)
	}
}

func TestOutputDegenerationGuardStopsRepeatedShortPhraseAcrossLines(t *testing.T) {
	guard := newOutputDegenerationGuard()
	if err := guard.Observe(strings.Repeat("今天是什么日子\n", 8)); err == nil || !errors.Is(err, errNoProgress) {
		t.Fatalf("periodic short phrase error = %v", err)
	}
}

func TestOutputDegenerationGuardAllowsShortOrdinaryRepetition(t *testing.T) {
	guard := newOutputDegenerationGuard()
	if err := guard.Observe(strings.Repeat("好的。", 12)); err != nil {
		t.Fatalf("short ordinary repetition must not trigger: %v", err)
	}
}
