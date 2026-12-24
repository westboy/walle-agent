package storage

import "testing"

func TestAttachmentDeliveryRoundTripAndDefaults(t *testing.T) {
	db := newTestDB(t)
	ctx := t.Context()
	repo := NewMessageRepo(db)
	runs := NewRunRepo(db, testTaskPolicy())
	conversations := NewConversationRepo(db)
	conv := &Conversation{Title: "交付", ModelID: "p::m"}
	if err := conversations.Create(ctx, conv); err != nil {
		t.Fatal(err)
	}

	defaulted, err := repo.StageAttachment(ctx, conv.ID, AttachmentInfo{Name: "a.txt", MediaType: "text/plain"}, []byte("hello"))
	if err != nil || defaulted.Delivery != AttachmentDeliveryInline {
		t.Fatalf("default delivery = %+v err=%v", defaulted, err)
	}
	workspaceInfo, err := repo.StageAttachment(ctx, conv.ID, AttachmentInfo{Name: "a.pdf", MediaType: "application/pdf", Delivery: AttachmentDeliveryWorkspace}, []byte("%PDF"))
	if err != nil || workspaceInfo.Delivery != AttachmentDeliveryWorkspace {
		t.Fatalf("workspace delivery = %+v err=%v", workspaceInfo, err)
	}
	if _, err := repo.StageAttachment(ctx, conv.ID, AttachmentInfo{Name: "bad.bin", Delivery: "other"}, []byte("x")); err == nil {
		t.Fatal("expected invalid delivery to be rejected")
	}

	loaded, err := repo.Attachment(ctx, conv.ID, workspaceInfo.ID)
	if err != nil || loaded.Delivery != AttachmentDeliveryWorkspace {
		t.Fatalf("loaded delivery = %+v err=%v", loaded, err)
	}

	input := PrepareRunInput{
		ConversationID: conv.ID, ModelRef: conv.ModelID, Content: "看附件",
		AttachmentIDs:          []string{defaulted.ID, workspaceInfo.ID},
		AttachmentEndpointHash: "endpoint-1",
	}
	if _, err := runs.Prepare(ctx, input); err != nil {
		t.Fatal(err)
	}

	withParts, err := repo.ListByConversationWithAttachments(ctx, conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	var foundWorkspace, foundInline bool
	for _, item := range withParts {
		for _, a := range item.Attachments {
			if a.ID == workspaceInfo.ID {
				foundWorkspace = a.Delivery == AttachmentDeliveryWorkspace
			}
			if a.ID == defaulted.ID {
				foundInline = a.Delivery == AttachmentDeliveryInline
			}
		}
	}
	if !foundWorkspace || !foundInline {
		t.Fatalf("ListByConversationWithAttachments delivery lost: %+v", withParts)
	}

	candidates, err := repo.RecentAttachmentCandidates(ctx, conv.ID, 2)
	if err != nil {
		t.Fatal(err)
	}
	gotByID := map[string]string{}
	for _, c := range candidates {
		gotByID[c.ID] = c.Delivery
	}
	if gotByID[workspaceInfo.ID] != AttachmentDeliveryWorkspace || gotByID[defaulted.ID] != AttachmentDeliveryInline {
		t.Fatalf("RecentAttachmentCandidates delivery = %v", gotByID)
	}
}
