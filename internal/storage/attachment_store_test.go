package storage

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLocalAttachmentStoreIsContentAddressedAndPersistent(t *testing.T) {
	root := t.TempDir()
	store := NewLocalAttachmentStore()
	content := []byte("content addressed attachment")
	object, err := store.Put(t.Context(), AttachmentProviderLocal, root, bytes.NewReader(content), int64(len(content)))
	if err != nil {
		t.Fatal(err)
	}
	expected := sha256.Sum256(content)
	if object.Key != hex.EncodeToString(expected[:]) || object.SHA256 != object.Key || object.Size != int64(len(content)) {
		t.Fatalf("object = %+v", object)
	}
	path := filepath.Join(root, object.Key[:2], object.Key)
	old := time.Now().Add(-365 * 24 * time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	reader, err := store.Open(t.Context(), AttachmentProviderLocal, root, object.Key)
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(reader)
	_ = reader.Close()
	if err != nil || !bytes.Equal(got, content) {
		t.Fatalf("read = %q, %v", got, err)
	}
	stat, err := store.Stat(t.Context(), AttachmentProviderLocal, root, object.Key)
	if err != nil || stat.Key != object.Key {
		t.Fatalf("stat = %+v, %v", stat, err)
	}
	temps, err := filepath.Glob(filepath.Join(root, ".walle-attachment-*"))
	if err != nil || len(temps) != 0 {
		t.Fatalf("temporary files = %v, %v", temps, err)
	}
}

func TestLocalAttachmentStoreRejectsCorruptObject(t *testing.T) {
	root := t.TempDir()
	store := NewLocalAttachmentStore()
	content := []byte("original")
	object, err := store.Put(t.Context(), AttachmentProviderLocal, root, bytes.NewReader(content), int64(len(content)))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, object.Key[:2], object.Key)
	if err := os.WriteFile(path, []byte("modified"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Stat(t.Context(), AttachmentProviderLocal, root, object.Key); !errors.Is(err, ErrAttachmentObjectCorrupt) {
		t.Fatalf("corrupt object error = %v", err)
	}
}

func TestLocalAttachmentStorePruneDoesNotDeleteReferencedObject(t *testing.T) {
	root := t.TempDir()
	store := NewLocalAttachmentStore()
	content := []byte("keep me")
	object, err := store.Put(t.Context(), AttachmentProviderLocal, root, bytes.NewReader(content), int64(len(content)))
	if err != nil {
		t.Fatal(err)
	}
	temp, err := os.CreateTemp(root, ".walle-attachment-interrupted-*")
	if err != nil {
		t.Fatal(err)
	}
	_ = temp.Close()
	removed, err := store.Prune(t.Context(), root, func(key string) (bool, error) { return key == object.Key, nil })
	if err != nil || removed != 1 {
		t.Fatalf("prune = %d, %v", removed, err)
	}
	if _, err := os.Stat(filepath.Join(root, object.Key[:2], object.Key)); err != nil {
		t.Fatalf("referenced object removed: %v", err)
	}
}
