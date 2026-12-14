package storage

import (
	"bytes"
	"errors"
	"testing"
)

func TestAttachmentClaimIsAtomicAndConversationScoped(t *testing.T) {
	db := newTestDB(t)
	ctx := t.Context()
	repo := NewMessageRepo(db)
	runs := NewRunRepo(db)
	conversations := NewConversationRepo(db)
	a, b := &Conversation{Title: "新对话", ModelID: "p::m"}, &Conversation{Title: "新对话", ModelID: "p::m"}
	for _, c := range []*Conversation{a, b} {
		if err := conversations.Create(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	stage := func(id string) AttachmentInfo {
		t.Helper()
		info, err := repo.StageAttachment(ctx, id, AttachmentInfo{Name: "example.png", MediaType: "image/png", Width: 10, Height: 20}, []byte("fixture"))
		if err != nil {
			t.Fatal(err)
		}
		return info
	}
	one, two, wrong := stage(a.ID), stage(a.ID), stage(b.ID)
	input := PrepareRunInput{ConversationID: a.ID, ModelRef: a.ModelID, AttachmentIDs: []string{two.ID, wrong.ID}}
	if _, err := runs.Prepare(ctx, input); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-owner claim: %v", err)
	}
	if list, err := repo.ListByConversation(ctx, a.ID); err != nil || len(list) != 0 {
		t.Fatal("partial turn committed", err)
	}
	if _, err := repo.Attachment(ctx, b.ID, one.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-chat preview: %v", err)
	}
	input.AttachmentIDs = []string{two.ID, one.ID}
	if _, err := runs.Prepare(ctx, input); err != nil {
		t.Fatal(err)
	}
	if _, err := runs.Prepare(ctx, input); !errors.Is(err, ErrNotFound) {
		t.Fatalf("already claimed: %v", err)
	}
	if err := repo.DiscardAttachment(ctx, a.ID, two.ID); err != nil {
		t.Fatal(err)
	}
	list, err := repo.ListByConversationWithProgress(ctx, a.ID)
	if err != nil || len(list) != 2 || len(list[0].Attachments) != 2 || list[0].Attachments[0].ID != two.ID {
		t.Fatal("ordered history", list, err)
	}
	if c, err := conversations.Get(ctx, a.ID); err != nil || c.Title != "图片 · 2 张" {
		t.Fatal("image-only title", c, err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	repo = NewMessageRepo(reopened)
	file, err := repo.Attachment(ctx, a.ID, two.ID)
	if err != nil || !bytes.Equal(file.Data, []byte("fixture")) {
		t.Fatal("lost saved image", err)
	}
	if _, err := repo.Attachment(ctx, b.ID, wrong.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal("orphan draft retained", err)
	}
	if err := NewConversationRepo(reopened).Delete(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Attachment(ctx, a.ID, two.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal("orphan attachment", err)
	}
}
