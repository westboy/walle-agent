package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"walle-agent/internal/secret"
	"walle-agent/internal/storage"
)

func TestEmbeddingClientOrdersByIndex(t *testing.T) {
	var gotAuth, gotModel string
	var gotInput []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/embeddings" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		gotAuth = r.Header.Get("Authorization")
		var req embeddingRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
		}
		gotModel = req.Model
		gotInput = req.Input
		// 故意乱序返回，验证按 index 归位到输入顺序
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{
				{"index": 1, "embedding": []float64{0, 1}},
				{"index": 0, "embedding": []float64{1, 0}},
			},
		})
	}))
	defer srv.Close()

	c := NewEmbeddingClient(srv.URL, "sk-test", "text-embedding-3-small")
	vecs, err := c.EmbedStrings(context.Background(), []string{"第一", "第二"})
	if err != nil {
		t.Fatalf("embed: %v", err)
	}
	if len(vecs) != 2 || vecs[0][0] != 1 || vecs[1][1] != 1 {
		t.Fatalf("vectors not ordered by input: %v", vecs)
	}
	if gotAuth != "Bearer sk-test" {
		t.Fatalf("unexpected auth header %q", gotAuth)
	}
	if gotModel != "text-embedding-3-small" || len(gotInput) != 2 {
		t.Fatalf("unexpected request model=%s input=%v", gotModel, gotInput)
	}
}

func TestEmbeddingClientRetriesServerError(t *testing.T) {
	attempts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		if attempts == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{{"index": 0, "embedding": []float64{1}}},
		})
	}))
	defer srv.Close()

	c := NewEmbeddingClient(srv.URL, "", "m")
	vecs, err := c.EmbedStrings(context.Background(), []string{"x"})
	if err != nil {
		t.Fatalf("expected retry success, got %v", err)
	}
	if len(vecs) != 1 || len(vecs[0]) != 1 {
		t.Fatalf("unexpected vectors %v", vecs)
	}
	if attempts != 2 {
		t.Fatalf("expected 2 attempts, got %d", attempts)
	}
}

func TestEmbeddingClientUnauthorizedNoRetry(t *testing.T) {
	attempts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"message": "bad key"}})
	}))
	defer srv.Close()

	c := NewEmbeddingClient(srv.URL, "bad", "m")
	_, err := c.EmbedStrings(context.Background(), []string{"x"})
	if err == nil || !strings.Contains(err.Error(), "API Key") {
		t.Fatalf("expected classified 401 error, got %v", err)
	}
	if attempts != 1 {
		t.Fatalf("401 should not retry, got %d attempts", attempts)
	}
}

func TestEmbeddingClientBatches(t *testing.T) {
	var batches [][]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req embeddingRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		batches = append(batches, req.Input)
		data := make([]map[string]any, len(req.Input))
		for i := range req.Input {
			data[i] = map[string]any{"index": i, "embedding": []float64{float64(i)}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	defer srv.Close()

	texts := make([]string, embeddingBatchSize+3)
	for i := range texts {
		texts[i] = fmt.Sprintf("t%d", i)
	}
	c := NewEmbeddingClient(srv.URL, "", "m")
	vecs, err := c.EmbedStrings(context.Background(), texts)
	if err != nil {
		t.Fatalf("embed: %v", err)
	}
	if len(vecs) != len(texts) {
		t.Fatalf("expected %d vectors, got %d", len(texts), len(vecs))
	}
	if len(batches) != 2 || len(batches[0]) != embeddingBatchSize || len(batches[1]) != 3 {
		t.Fatalf("unexpected batching: %v", batches)
	}
	// 顺序保持：第二批的首个向量对应该批 index 0
	if vecs[embeddingBatchSize][0] != 0 {
		t.Fatalf("batch boundary vector mismatch: %v", vecs[embeddingBatchSize])
	}
}

func TestNewEmbedderFromRef(t *testing.T) {
	t.Setenv("WALLE_INSECURE_MEM_KEYRING", "1")
	dir := t.TempDir()
	t.Setenv("WALLE_DATA_DIR", dir)
	db, err := storage.Open()
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}
	defer db.Close()
	repo := storage.NewProviderRepo(db)
	ctx := context.Background()

	p := &storage.Provider{Name: "测试", BaseURL: "https://api.example.com/v1", Enabled: true}
	if err := repo.Create(ctx, p); err != nil {
		t.Fatalf("create provider: %v", err)
	}
	if err := secret.SetProviderKey(p.ID, "sk-x"); err != nil {
		t.Fatalf("set key: %v", err)
	}

	emb, err := NewEmbedderFromRef(ctx, repo, p.ID+"::text-embedding")
	if err != nil {
		t.Fatalf("new embedder: %v", err)
	}
	if _, ok := emb.(*EmbeddingClient); !ok {
		t.Fatalf("expected *EmbeddingClient, got %T", emb)
	}

	// 引用格式错误
	if _, err := NewEmbedderFromRef(ctx, repo, "bad-ref"); err == nil {
		t.Fatal("expected error for malformed ref")
	}
	// Provider 不存在
	if _, err := NewEmbedderFromRef(ctx, repo, "missing::m"); err == nil {
		t.Fatal("expected error for missing provider")
	}
	// 未配置 Key 且非本地端点
	remote := &storage.Provider{Name: "远程", BaseURL: "https://api.remote.com", Enabled: true}
	if err := repo.Create(ctx, remote); err != nil {
		t.Fatalf("create remote provider: %v", err)
	}
	if _, err := NewEmbedderFromRef(ctx, repo, remote.ID+"::m"); err == nil {
		t.Fatal("expected error for missing api key")
	}
	// 本地端点免 Key
	local := &storage.Provider{Name: "Ollama", BaseURL: "http://localhost:11434/v1", Enabled: true}
	if err := repo.Create(ctx, local); err != nil {
		t.Fatalf("create local provider: %v", err)
	}
	if _, err := NewEmbedderFromRef(ctx, repo, local.ID+"::nomic"); err != nil {
		t.Fatalf("local endpoint should not require key: %v", err)
	}
}

func TestNewEmbedderFromRefRejectsDisabledProvider(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}
	defer db.Close()
	repo := storage.NewProviderRepo(db)
	provider := &storage.Provider{Name: "已停用", BaseURL: "https://api.example.com/v1", Enabled: false}
	if err := repo.Create(context.Background(), provider); err != nil {
		t.Fatalf("create provider: %v", err)
	}
	if _, err := NewEmbedderFromRef(context.Background(), repo, provider.ID+"::emb"); !errors.Is(err, ErrProviderDisabled) {
		t.Fatalf("expected ErrProviderDisabled, got %v", err)
	}
}
