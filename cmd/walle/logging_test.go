package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"walle-agent/internal/secret"
	"walle-agent/internal/storage"

	"github.com/zalando/go-keyring"
)

// 两次独立装配使用同一目录，验证真实 HTTP、Eino、CLI 输出及重开后的日志关联。
func TestCLIOutputAndRunLog(t *testing.T) {
	for _, format := range []string{"text", "json"} {
		t.Run(format, func(t *testing.T) {
			t.Setenv("WALLE_LOG_FORMAT", format)
			checkCLIOutputAndRunLog(t, format)
		})
	}
}

func checkCLIOutputAndRunLog(t *testing.T, format string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("WALLE_DATA_DIR", dir)
	t.Setenv("WALLE_WORKSPACE", t.TempDir())
	t.Setenv("WALLE_LOG_LEVEL", "debug")
	t.Setenv("WALLE_LOG_FILE", "1")
	keyring.MockInit()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Model string }
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Error(err)
			return
		}
		if in.Model == "private-bad" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"error":{"message":"private-provider-body","type":"unauthorized"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: "+`{"choices":[{"index":0,"delta":{"role":"assistant","content":"private-answer"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	p := &storage.Provider{Name: "local", BaseURL: server.URL + "/v1", ModelsJSON: `[{"id":"private-good"},{"id":"private-bad"}]`, Enabled: true}
	if err := storage.NewProviderRepo(db).Create(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := secret.SetProviderKey(p.ID, "private-fake"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = secret.DeleteProviderKey(p.ID) })
	output, err := os.CreateTemp(dir, "cli-output")
	if err != nil {
		t.Fatal(err)
	}
	defer output.Close()
	stdout := os.Stdout
	defer func() { os.Stdout = stdout }()
	os.Stdout = output
	invoke := func(name string) error {
		return cmdRun([]string{"--prompt", "private-question", "--model", p.ID + "::" + name, "--preset", "standard"})
	}
	if err := invoke("private-good"); err != nil {
		t.Fatal(err)
	}
	failure := invoke("private-bad")
	os.Stdout = stdout
	if failure == nil || strings.Contains(failure.Error(), "private-") {
		t.Fatalf("unsafe or missing failure: %v", failure)
	}
	body, err := os.ReadFile(output.Name())
	if err != nil || strings.TrimSpace(string(body)) != "private-answer" {
		t.Fatalf("stdout %q %v", body, err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "logs", "walle.log"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte("private-")) || bytes.Contains(data, []byte(server.URL)) {
		t.Fatal("log contains protected content")
	}
	if format == "text" {
		log := string(data)
		if strings.Count(log, "run.started ") != 2 || strings.Count(log, "run.finished ") != 1 ||
			strings.Count(log, "run.failed ") != 1 {
			t.Fatal("unexpected terminal record count")
		}
		for _, line := range strings.Split(log, "\n") {
			if !strings.Contains(line, "run.failed ") {
				continue
			}
			_, tail, _ := strings.Cut(line, "run_id=")
			id, _, _ := strings.Cut(tail, " ")
			if id == "" || !strings.Contains(failure.Error(), id) || !strings.Contains(line, "agent/engine.go:") || !strings.Contains(line, "http_status=401") ||
				!strings.Contains(line, "failure_code=provider_auth") || strings.Contains(line, "{") {
				t.Fatal("text log lost run identity or HTTP classification")
			}
		}
		return
	}
	counts := map[string]int{}
	for _, line := range bytes.Split(bytes.TrimSpace(data), []byte("\n")) {
		var event struct {
			Event       string
			RunID       string `json:"run_id"`
			HTTPStatus  int    `json:"http_status"`
			FailureCode string `json:"failure_code"`
			RequestID   string `json:"request_id"`
			Stack       []string
		}
		if err := json.Unmarshal(line, &event); err != nil {
			t.Fatal(err)
		}
		counts[event.Event]++
		if event.Event == "run.failed" && (event.RunID == "" || !strings.Contains(failure.Error(), event.RunID) || event.HTTPStatus != http.StatusUnauthorized || event.FailureCode != "provider_auth" || len(event.Stack) > 0) {
			t.Fatal(event)
		}
		if event.Event == "model.attempt" && (event.RequestID == "" || event.RunID == "") {
			t.Fatal(event)
		}
	}
	if counts["run.started"] != 2 || counts["run.failed"] != 1 || counts["run.finished"] != 1 || counts["model.attempt"] < 2 {
		t.Fatal(counts)
	}
}
