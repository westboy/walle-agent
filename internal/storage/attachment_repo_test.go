package storage

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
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
	input := PrepareRunInput{ConversationID: a.ID, ModelRef: a.ModelID, AttachmentIDs: []string{two.ID, wrong.ID}, AttachmentEndpointHash: "endpoint-a"}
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
	first, err := runs.Prepare(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	second, err := runs.Prepare(ctx, input)
	if err != nil {
		t.Fatalf("explicit history reference: %v", err)
	}
	refs, err := runs.ListAttachmentRefs(ctx, a.ID, second.Run.ID)
	if err != nil || len(refs) != 2 || refs[0].Source != AttachmentRefExplicit || refs[1].AttachmentID != one.ID {
		t.Fatalf("explicit refs = %+v, %v", refs, err)
	}
	if first.Run.ID == second.Run.ID {
		t.Fatal("explicit reference reused the original run")
	}
	if err := repo.DiscardAttachment(ctx, a.ID, two.ID); err != nil {
		t.Fatal(err)
	}
	list, err := repo.ListByConversationWithProgress(ctx, a.ID)
	if err != nil || len(list) != 4 || len(list[0].Attachments) != 2 || list[0].Attachments[0].ID != two.ID {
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

func TestAttachmentRepoStoresBytesOutsideSQLite(t *testing.T) {
	db := newTestDB(t)
	ctx := t.Context()
	repo := NewMessageRepo(db)
	conversations := NewConversationRepo(db)
	conversation := &Conversation{Title: "附件存储", ModelID: "p::m"}
	if err := conversations.Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	content := []byte("persistent attachment bytes")
	info, err := repo.StageAttachment(ctx, conversation.ID, AttachmentInfo{Name: "note.txt", MediaType: "text/plain"}, content)
	if err != nil {
		t.Fatal(err)
	}
	var data []byte
	var provider, root, key, hash string
	if err := db.SQL.QueryRowContext(ctx, `SELECT data,storage_provider,storage_root,storage_key,sha256 FROM chat_attachments WHERE id=?`, info.ID).
		Scan(&data, &provider, &root, &key, &hash); err != nil {
		t.Fatal(err)
	}
	if data != nil || provider != AttachmentProviderLocal || root == "" || key == "" || hash != key {
		t.Fatalf("attachment metadata = data:%v provider:%q root:%q key:%q hash:%q", data, provider, root, key, hash)
	}
	expected := sha256.Sum256(content)
	if key != hex.EncodeToString(expected[:]) {
		t.Fatalf("object key = %q", key)
	}
	if _, err := os.Stat(filepath.Join(root, key[:2], key)); err != nil {
		t.Fatalf("object file missing: %v", err)
	}
	got, err := repo.Attachment(ctx, conversation.ID, info.ID)
	if err != nil || !bytes.Equal(got.Data, content) {
		t.Fatalf("read attachment = %+v, %v", got, err)
	}
}

func TestAttachmentRepoMigratesLegacyBlobIdempotently(t *testing.T) {
	db := newTestDB(t)
	ctx := t.Context()
	repo := NewMessageRepo(db)
	conversations := NewConversationRepo(db)
	conversation := &Conversation{Title: "旧附件", ModelID: "p::m"}
	if err := conversations.Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	message := &Message{ConversationID: conversation.ID, Role: RoleUser, Status: StatusDone}
	if err := repo.Create(ctx, message); err != nil {
		t.Fatal(err)
	}
	content := []byte("legacy blob content")
	if _, err := db.SQL.ExecContext(ctx, `INSERT INTO chat_attachments(
		id,conversation_id,message_id,ordinal,name,media_type,byte_size,width,height,data,
		storage_provider,storage_root,storage_key,sha256
	) VALUES(?,?,?,?,?,?,?,?,?,?,'sqlite','','','')`, "legacy-attachment", conversation.ID, message.ID, 0,
		"legacy.txt", "text/plain", len(content), 0, 0, content); err != nil {
		t.Fatal(err)
	}
	root := defaultAttachmentRoot(db.DataDir())
	migrated, err := repo.MigrateAttachmentBlobs(ctx, root)
	if err != nil || migrated != 1 {
		t.Fatalf("migrate = %d, %v", migrated, err)
	}
	migrated, err = repo.MigrateAttachmentBlobs(ctx, root)
	if err != nil || migrated != 0 {
		t.Fatalf("repeat migrate = %d, %v", migrated, err)
	}
	var data []byte
	if err := db.SQL.QueryRowContext(ctx, `SELECT data FROM chat_attachments WHERE id='legacy-attachment'`).Scan(&data); err != nil {
		t.Fatal(err)
	}
	if data != nil {
		t.Fatal("legacy blob was not cleared after verified migration")
	}
	got, err := repo.Attachment(ctx, conversation.ID, "legacy-attachment")
	if err != nil || !bytes.Equal(got.Data, content) {
		t.Fatalf("migrated attachment = %+v, %v", got, err)
	}
}

func TestAttachmentRepoPruneKeepsSharedObjectsUntilLastReference(t *testing.T) {
	db := newTestDB(t)
	ctx := t.Context()
	repo := NewMessageRepo(db)
	conversations := NewConversationRepo(db)
	conversation := &Conversation{Title: "附件去重", ModelID: "p::m"}
	if err := conversations.Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	content := []byte("shared content")
	first, err := repo.StageAttachment(ctx, conversation.ID, AttachmentInfo{Name: "one.txt", MediaType: "text/plain"}, content)
	if err != nil {
		t.Fatal(err)
	}
	second, err := repo.StageAttachment(ctx, conversation.ID, AttachmentInfo{Name: "two.txt", MediaType: "text/plain"}, content)
	if err != nil {
		t.Fatal(err)
	}
	var key string
	if err := db.SQL.QueryRowContext(ctx, `SELECT storage_key FROM chat_attachments WHERE id=?`, first.ID).Scan(&key); err != nil {
		t.Fatal(err)
	}
	if err := repo.DiscardAttachment(ctx, conversation.ID, first.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Attachment(ctx, conversation.ID, second.ID); err != nil {
		t.Fatalf("shared object removed too early: %v", err)
	}
	if err := repo.DiscardAttachment(ctx, conversation.ID, second.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Attachment(ctx, conversation.ID, second.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("discarded attachment still readable: %v", err)
	}
	if _, err := os.Stat(filepath.Join(defaultAttachmentRoot(db.DataDir()), key[:2], key)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("orphan object still exists: %v", err)
	}
}

func TestAttachmentRepoStorageSwitchKeepsHistory(t *testing.T) {
	db := newTestDB(t)
	ctx := t.Context()
	repo := NewMessageRepo(db)
	conversations := NewConversationRepo(db)
	conversation := &Conversation{Title: "切换目录", ModelID: "p::m"}
	if err := conversations.Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	oldAttachment, err := repo.StageAttachment(ctx, conversation.ID, AttachmentInfo{Name: "old.txt", MediaType: "text/plain"}, []byte("old root"))
	if err != nil {
		t.Fatal(err)
	}
	newRoot := t.TempDir()
	if err := repo.SetAttachmentStorage(NewLocalAttachmentStore(), newRoot); err != nil {
		t.Fatal(err)
	}
	newAttachment, err := repo.StageAttachment(ctx, conversation.ID, AttachmentInfo{Name: "new.txt", MediaType: "text/plain"}, []byte("new root"))
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{oldAttachment.ID: "old root", newAttachment.ID: "new root"} {
		attachment, err := repo.Attachment(ctx, conversation.ID, id)
		if err != nil || string(attachment.Data) != want {
			t.Fatalf("attachment %s = %+v, %v", id, attachment, err)
		}
	}
}

func TestAttachmentObjectStorageMigrationPreservesLegacyRows(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("WALLE_DATA_DIR", dir)
	legacy, err := sql.Open("sqlite", filepath.Join(dir, "walle.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := legacy.Exec(`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at DATETIME NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	entries, err := fs.Glob(migrationsFS, "migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		var version int
		if _, err := fmt.Sscanf(filepath.Base(entry), "%d_", &version); err != nil {
			t.Fatal(err)
		}
		if version >= 48 {
			break
		}
		script, err := migrationsFS.ReadFile(entry)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := legacy.Exec(string(script)); err != nil {
			t.Fatalf("apply %s: %v", entry, err)
		}
		if _, err := legacy.Exec(`INSERT INTO schema_migrations(version,applied_at) VALUES(?,CURRENT_TIMESTAMP)`, version); err != nil {
			t.Fatal(err)
		}
	}
	applyWorkspaceIdentityMigrationForTest(t, legacy)
	old := &DB{SQL: legacy}
	conversation := &Conversation{Title: "旧库附件", ModelID: "p::m"}
	if err := NewConversationRepo(old).Create(t.Context(), conversation); err != nil {
		t.Fatal(err)
	}
	message := &Message{ConversationID: conversation.ID, Role: RoleUser, Status: StatusDone}
	if err := NewMessageRepo(old).Create(t.Context(), message); err != nil {
		t.Fatal(err)
	}
	content := []byte("blob before schema migration")
	if _, err := legacy.ExecContext(t.Context(), `INSERT INTO chat_attachments(
		id,conversation_id,message_id,ordinal,name,media_type,byte_size,width,height,data
	) VALUES(?,?,?,?,?,?,?,?,?,?)`, "pre-migration-attachment", conversation.ID, message.ID, 0,
		"legacy.txt", "text/plain", len(content), 0, 0, content); err != nil {
		t.Fatal(err)
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}

	db, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var preserved []byte
	var provider string
	if err := db.SQL.QueryRowContext(t.Context(), `SELECT data,storage_provider FROM chat_attachments WHERE id='pre-migration-attachment'`).Scan(&preserved, &provider); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(preserved, content) || provider != AttachmentProviderSQLite {
		t.Fatalf("schema migration lost legacy row: data:%q provider:%q", preserved, provider)
	}
	repo := NewMessageRepo(db)
	migrated, err := repo.MigrateAttachmentBlobs(t.Context(), defaultAttachmentRoot(db.DataDir()))
	if err != nil || migrated != 1 {
		t.Fatalf("post-migration export = %d, %v", migrated, err)
	}
	attachment, err := repo.Attachment(t.Context(), conversation.ID, "pre-migration-attachment")
	if err != nil || !bytes.Equal(attachment.Data, content) {
		t.Fatalf("exported attachment = %+v, %v", attachment, err)
	}
}

func TestRunAttachmentRefsRecordNewExplicitAndInherited(t *testing.T) {
	db := newTestDB(t)
	ctx := t.Context()
	repo := NewMessageRepo(db)
	runs := NewRunRepo(db)
	conversations := NewConversationRepo(db)
	conversation := &Conversation{Title: "引用记录", ModelID: "p::m"}
	if err := conversations.Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	one, err := repo.StageAttachment(ctx, conversation.ID, AttachmentInfo{Name: "one.txt", MediaType: "text/plain"}, []byte("one"))
	if err != nil {
		t.Fatal(err)
	}
	two, err := repo.StageAttachment(ctx, conversation.ID, AttachmentInfo{Name: "two.txt", MediaType: "text/plain"}, []byte("two"))
	if err != nil {
		t.Fatal(err)
	}
	ref := func(id, source string, ordinal int) RunAttachmentRefInput {
		return RunAttachmentRefInput{AttachmentID: id, Source: source, Ordinal: ordinal, EndpointHash: "endpoint-a"}
	}
	first, err := runs.Prepare(ctx, PrepareRunInput{ConversationID: conversation.ID, ModelRef: conversation.ModelID, Content: "一", AttachmentIDs: []string{one.ID}, AttachmentEndpointHash: "endpoint-a"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := runs.Prepare(ctx, PrepareRunInput{ConversationID: conversation.ID, ModelRef: conversation.ModelID, Content: "二",
		AttachmentIDs: []string{one.ID, two.ID}, AttachmentRefs: []RunAttachmentRefInput{ref(one.ID, AttachmentRefExplicit, 0), ref(two.ID, AttachmentRefNew, 1)}, AttachmentEndpointHash: "endpoint-a"})
	if err != nil {
		t.Fatal(err)
	}
	third, err := runs.Prepare(ctx, PrepareRunInput{ConversationID: conversation.ID, ModelRef: conversation.ModelID, Content: "三",
		AttachmentIDs: []string{one.ID}, AttachmentRefs: []RunAttachmentRefInput{ref(one.ID, AttachmentRefInherited, 0)}, AttachmentEndpointHash: "endpoint-a"})
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		runID string
		want  []string
	}{
		{first.Run.ID, []string{AttachmentRefNew}},
		{second.Run.ID, []string{AttachmentRefExplicit, AttachmentRefNew}},
		{third.Run.ID, []string{AttachmentRefInherited}},
	} {
		refs, err := runs.ListAttachmentRefs(ctx, conversation.ID, test.runID)
		if err != nil || len(refs) != len(test.want) {
			t.Fatalf("refs for %s = %+v, %v", test.runID, refs, err)
		}
		for index, source := range test.want {
			if refs[index].Source != source || refs[index].Ordinal != index || refs[index].EndpointHash != "endpoint-a" {
				t.Fatalf("ref %d = %+v", index, refs[index])
			}
		}
	}
	var endpointHash string
	if err := db.SQL.QueryRowContext(ctx, `SELECT endpoint_hash FROM chat_attachments WHERE id=?`, one.ID).Scan(&endpointHash); err != nil || endpointHash != "endpoint-a" {
		t.Fatalf("original endpoint hash = %q, %v", endpointHash, err)
	}
	if _, err := runs.Prepare(ctx, PrepareRunInput{ConversationID: conversation.ID, ModelRef: conversation.ModelID, Content: "四",
		AttachmentIDs: []string{one.ID}, AttachmentRefs: []RunAttachmentRefInput{ref(one.ID, AttachmentRefInherited, 0)}, AttachmentEndpointHash: "endpoint-a"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("inheritance outside two user turns = %v", err)
	}
	if _, err := runs.Prepare(ctx, PrepareRunInput{ConversationID: conversation.ID, ModelRef: conversation.ModelID, Content: "四",
		AttachmentIDs: []string{one.ID}, AttachmentRefs: []RunAttachmentRefInput{ref(one.ID, AttachmentRefExplicit, 0)}, AttachmentEndpointHash: "endpoint-b"}); err != nil {
		t.Fatalf("explicit cross-endpoint reference = %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	refs, err := NewRunRepo(reopened).ListAttachmentRefs(ctx, conversation.ID, third.Run.ID)
	if err != nil || len(refs) != 1 || refs[0].Source != AttachmentRefInherited || refs[0].EndpointHash != "endpoint-a" {
		t.Fatalf("refs after restart = %+v, %v", refs, err)
	}
}

func TestRecentAttachmentCandidatesLimitedToTwoUserTurns(t *testing.T) {
	db := newTestDB(t)
	ctx := t.Context()
	repo := NewMessageRepo(db)
	runs := NewRunRepo(db)
	conversations := NewConversationRepo(db)
	conversation := &Conversation{Title: "继承窗口", ModelID: "p::m"}
	if err := conversations.Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	attachment, err := repo.StageAttachment(ctx, conversation.ID, AttachmentInfo{Name: "one.txt", MediaType: "text/plain"}, []byte("one"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runs.Prepare(ctx, PrepareRunInput{ConversationID: conversation.ID, ModelRef: conversation.ModelID, Content: "一", AttachmentIDs: []string{attachment.ID}, AttachmentEndpointHash: "endpoint-a"}); err != nil {
		t.Fatal(err)
	}
	if _, err := runs.Prepare(ctx, PrepareRunInput{ConversationID: conversation.ID, ModelRef: conversation.ModelID, Content: "二"}); err != nil {
		t.Fatal(err)
	}
	candidates, err := repo.RecentAttachmentCandidates(ctx, conversation.ID, 2)
	if err != nil || len(candidates) != 1 || candidates[0].ID != attachment.ID || candidates[0].EndpointHash != "endpoint-a" {
		t.Fatalf("candidates inside window = %+v, %v", candidates, err)
	}
	if _, err := runs.Prepare(ctx, PrepareRunInput{ConversationID: conversation.ID, ModelRef: conversation.ModelID, Content: "三"}); err != nil {
		t.Fatal(err)
	}
	candidates, err = repo.RecentAttachmentCandidates(ctx, conversation.ID, 2)
	if err != nil || len(candidates) != 0 {
		t.Fatalf("candidates outside window = %+v, %v", candidates, err)
	}
}
