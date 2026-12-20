package agent

import (
	"strings"
	"testing"

	"walle-agent/internal/storage"
)

func TestTaskResumeTextGuidesRetryFromOperationFailure(t *testing.T) {
	tests := []struct {
		name       string
		notStarted bool
		want       []string
	}{
		{
			name:       "provably not started",
			notStarted: true,
			want:       []string{"可证明未执行", "修改参数后重试", "不要原样重复"},
		},
		{
			name:       "may have had effects",
			notStarted: false,
			want:       []string{"可能已有部分效果", "先核验实际结果", "不得自动重放"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			facts := &storage.TaskResumeFacts{
				Task: &storage.ConversationTask{
					ID:        "task-1",
					ProjectID: "project-1",
					Title:     "修复长任务",
				},
				Operations: []storage.TaskOperation{
					{
						ID:         "operation-1",
						ToolName:   "shell",
						Status:     storage.TaskOperationFailed,
						NotStarted: tt.notStarted,
						Evidence:   "exit status 1",
					},
				},
			}

			got, _ := taskResumeText(facts)

			for _, fragment := range tt.want {
				if !strings.Contains(got, fragment) {
					t.Fatalf("resume text = %q, want fragment %q", got, fragment)
				}
			}
		})
	}
}
