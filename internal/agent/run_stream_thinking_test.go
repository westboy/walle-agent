package agent

import (
	"testing"

	"walle-agent/internal/storage"
)

func TestRunStreamWritesRawThinkingOnlyWithoutOrderedProgress(t *testing.T) {
	for _, tc := range []struct {
		name     string
		progress *conversationProgress
		want     int
	}{
		{name: "legacy raw path", want: 1},
		{name: "ordered progress", progress: &conversationProgress{}, want: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var parts []storage.MessagePart
			stream := newRunStream(runStreamConfig{
				progress: tc.progress,
				appendPart: func(part *storage.MessagePart) error {
					parts = append(parts, *part)
					return nil
				},
			})
			stream.thinkBuf.WriteString("streamed reasoning")
			if err := stream.flush(); err != nil {
				t.Fatal(err)
			}
			if len(parts) != tc.want {
				t.Fatalf("raw thinking parts = %d, want %d", len(parts), tc.want)
			}
			if tc.want == 1 && (parts[0].Type != storage.PartThinking || parts[0].Content != "streamed reasoning") {
				t.Fatalf("unexpected raw thinking part: %+v", parts)
			}
		})
	}
}
