package services

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"walle-agent/internal/lifecycle"
	"walle-agent/internal/provider"
	"walle-agent/internal/rag"
	"walle-agent/internal/storage"

	"go.uber.org/zap"
)

type serviceEmbedderFunc func(context.Context, []string) ([][]float64, error)

func (f serviceEmbedderFunc) EmbedStrings(ctx context.Context, texts []string) ([][]float64, error) {
	return f(ctx, texts)
}

func newRAGServiceForTest(t *testing.T, factory rag.EmbedderFactory, validators ...EmbeddingModelValidator) (*RAGService, *rag.Store) {
	t.Helper()
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := rag.NewStore(storage.NewDocumentRepo(db), storage.NewChunkRepo(db), storage.NewRAGRepo(db), nil, zap.NewNop(), factory)
	if err := store.SetEmbeddingModel(context.Background(), "p1::emb"); err != nil {
		t.Fatalf("set model: %v", err)
	}
	var validator EmbeddingModelValidator
	if len(validators) > 0 {
		validator = validators[0]
	}
	return NewRAGService(store, nil, lifecycle.New(), validator), store
}

func waitForRAGJob(t *testing.T, service *RAGService, id string, status string) *ImportJobDTO {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		job, err := service.GetImportJob(id)
		if err != nil {
			t.Fatalf("get job: %v", err)
		}
		if job.Status == status {
			return job
		}
		time.Sleep(10 * time.Millisecond)
	}
	job, _ := service.GetImportJob(id)
	t.Fatalf("job %s did not reach %s: %+v", id, status, job)
	return nil
}

func TestRAGServiceAsyncImportAndDuplicate(t *testing.T) {
	service, store := newRAGServiceForTest(t, func(context.Context, string) (provider.Embedder, error) {
		return serviceEmbedderFunc(func(_ context.Context, texts []string) ([][]float64, error) {
			vectors := make([][]float64, len(texts))
			for i := range vectors {
				vectors[i] = []float64{1}
			}
			return vectors, nil
		}), nil
	})
	path := filepath.Join(t.TempDir(), "async.md")
	if err := os.WriteFile(path, []byte("async content"), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}

	started, err := service.StartImport(path, false)
	if err != nil {
		t.Fatalf("start import: %v", err)
	}
	completed := waitForRAGJob(t, service, started.ID, "completed")
	if completed.DocumentID == "" || completed.Stage != "complete" {
		t.Fatalf("unexpected completed job: %+v", completed)
	}
	documents, err := store.ListDocuments(context.Background())
	if err != nil || len(documents) != 1 {
		t.Fatalf("expected one document: %+v (%v)", documents, err)
	}

	duplicate, err := service.StartImport(path, false)
	if err != nil {
		t.Fatalf("start duplicate: %v", err)
	}
	job := waitForRAGJob(t, service, duplicate.ID, "duplicate")
	if job.ErrorCode != rag.ErrorCodeDuplicate || job.DocumentID != completed.DocumentID {
		t.Fatalf("unexpected duplicate job: %+v", job)
	}
}

func TestRAGServiceRejectsInvalidEmbeddingModelBeforePersisting(t *testing.T) {
	factory := func(context.Context, string) (provider.Embedder, error) { return nil, nil }
	var validatedRef, validatedCurrentRef string
	service, store := newRAGServiceForTest(t, factory, func(_ context.Context, ref, currentRef string) error {
		validatedRef = ref
		validatedCurrentRef = currentRef
		return provider.ErrModelNotEmbedding
	})
	if err := service.SetEmbeddingModel("p1::chat"); !errors.Is(err, provider.ErrModelNotEmbedding) {
		t.Fatalf("expected embedding validation error, got %v", err)
	}
	if validatedRef != "p1::chat" {
		t.Fatalf("validated ref = %q", validatedRef)
	}
	if validatedCurrentRef != "p1::emb" {
		t.Fatalf("validated current ref = %q", validatedCurrentRef)
	}
	current, err := store.CurrentEmbeddingModel(context.Background())
	if err != nil {
		t.Fatalf("current embedding model: %v", err)
	}
	if current != "p1::emb" {
		t.Fatalf("invalid model was persisted: %q", current)
	}
}

func TestRAGServiceCancelImportPersistsRetryableFailure(t *testing.T) {
	started := make(chan struct{})
	service, store := newRAGServiceForTest(t, func(context.Context, string) (provider.Embedder, error) {
		return serviceEmbedderFunc(func(ctx context.Context, texts []string) ([][]float64, error) {
			close(started)
			<-ctx.Done()
			return nil, ctx.Err()
		}), nil
	})
	path := filepath.Join(t.TempDir(), "cancel.md")
	if err := os.WriteFile(path, []byte("cancel content"), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}
	job, err := service.StartImport(path, false)
	if err != nil {
		t.Fatalf("start import: %v", err)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("embedding did not start")
	}
	if _, err := service.CancelImport(job.ID); err != nil {
		t.Fatalf("cancel import: %v", err)
	}
	cancelled := waitForRAGJob(t, service, job.ID, "cancelled")
	if cancelled.ErrorCode != rag.ErrorCodeCancelled {
		t.Fatalf("unexpected cancelled job: %+v", cancelled)
	}
	documents, err := store.ListDocuments(context.Background())
	if err != nil || len(documents) != 1 {
		t.Fatalf("expected cancelled document: %+v (%v)", documents, err)
	}
	if documents[0].Status != storage.DocumentStatusError || documents[0].ErrorCode != rag.ErrorCodeCancelled || documents[0].ErrorAction != rag.ErrorActionRetry {
		t.Fatalf("cancelled document is not retryable: %+v", documents[0])
	}
}
