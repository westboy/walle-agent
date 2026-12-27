package storage

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

func createConversationPageFixture(t *testing.T, db *DB, repo *ConversationRepo, id, title, projectID string, pinned, archived bool, updatedAt time.Time) {
	t.Helper()
	conversation := &Conversation{ID: id, Title: title, ModelID: "p::m", ProjectID: projectID, Pinned: pinned, Archived: archived}
	if err := repo.Create(context.Background(), conversation); err != nil {
		t.Fatalf("create conversation %s: %v", id, err)
	}
	if _, err := db.SQL.Exec(`UPDATE conversations SET updated_at = ?, pinned = ?, archived = ?, project_id = ? WHERE id = ?`,
		updatedAt, pinned, archived, nullIfEmpty(projectID), id); err != nil {
		t.Fatalf("set conversation fixture %s: %v", id, err)
	}
}

func TestConversationRepoPageUsesStableCursorOrder(t *testing.T) {
	db := newTestDB(t)
	repo := NewConversationRepo(db)
	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	for i := 0; i < 25; i++ {
		createConversationPageFixture(t, db, repo, fmt.Sprintf("dialogue-%02d", i), fmt.Sprintf("对话 %02d", i), "", i%7 == 0, false, base.Add(time.Duration(i%3)*time.Minute))
	}
	createConversationPageFixture(t, db, repo, "archived", "已归档", "", true, true, base.Add(time.Hour))

	var got []string
	cursor := ""
	for pageIndex := 0; pageIndex < 3; pageIndex++ {
		page, err := repo.ListPage(context.Background(), ConversationPageFilter{Scope: ConversationPageDialogues, Cursor: cursor, Limit: 10})
		if err != nil {
			t.Fatalf("list page %d: %v", pageIndex, err)
		}
		wantLen := 10
		if pageIndex == 2 {
			wantLen = 5
		}
		if len(page.Items) != wantLen {
			t.Fatalf("page %d length = %d, want %d", pageIndex, len(page.Items), wantLen)
		}
		if page.HasMore != (pageIndex < 2) {
			t.Fatalf("page %d hasMore = %v", pageIndex, page.HasMore)
		}
		if (page.NextCursor != "") != page.HasMore {
			t.Fatalf("page %d cursor = %q, hasMore = %v", pageIndex, page.NextCursor, page.HasMore)
		}
		for _, item := range page.Items {
			got = append(got, item.ID)
		}
		cursor = page.NextCursor
	}

	if len(got) != 25 {
		t.Fatalf("collected %d conversations, want 25", len(got))
	}
	seen := make(map[string]bool, len(got))
	for _, id := range got {
		if seen[id] {
			t.Fatalf("duplicate conversation across pages: %s", id)
		}
		seen[id] = true
		if id == "archived" {
			t.Fatal("archived conversation leaked into sidebar page")
		}
	}

	byID := make(map[string]Conversation, len(got))
	all, err := repo.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range all {
		byID[item.ID] = item
	}
	for i := 1; i < len(got); i++ {
		previous := byID[got[i-1]]
		current := byID[got[i]]
		if previous.Pinned && !current.Pinned {
			continue
		}
		if previous.Pinned == current.Pinned && previous.UpdatedAt.After(current.UpdatedAt) {
			continue
		}
		if previous.Pinned == current.Pinned && previous.UpdatedAt.Equal(current.UpdatedAt) && previous.ID > current.ID {
			continue
		}
		t.Fatalf("unstable order at %d: %+v before %+v", i, previous, current)
	}
}

func TestConversationRepoPageScopesProjectsAndRejectsForeignCursor(t *testing.T) {
	db := newTestDB(t)
	convRepo := NewConversationRepo(db)
	projectRepo := NewProjectRepo(db)
	ctx := context.Background()
	projectA, err := projectRepo.Open(ctx, t.TempDir(), "project-a", "项目 A", "identity-a")
	if err != nil {
		t.Fatal(err)
	}
	projectB, err := projectRepo.Open(ctx, t.TempDir(), "project-b", "项目 B", "identity-b")
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	for i := 0; i < 12; i++ {
		createConversationPageFixture(t, db, convRepo, fmt.Sprintf("a-%02d", i), "项目 A", projectA.ID, false, false, base.Add(time.Duration(i)*time.Minute))
	}
	for i := 0; i < 3; i++ {
		createConversationPageFixture(t, db, convRepo, fmt.Sprintf("b-%02d", i), "项目 B", projectB.ID, false, false, base.Add(time.Duration(i)*time.Minute))
	}
	createConversationPageFixture(t, db, convRepo, "standalone", "独立对话", "", false, false, base)

	first, err := convRepo.ListPage(ctx, ConversationPageFilter{Scope: ConversationPageProject, ProjectID: projectA.ID, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Items) != 10 || !first.HasMore || first.NextCursor == "" {
		t.Fatalf("first project page = %+v", first)
	}
	second, err := convRepo.ListPage(ctx, ConversationPageFilter{Scope: ConversationPageProject, ProjectID: projectA.ID, Cursor: first.NextCursor, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Items) != 2 || second.HasMore {
		t.Fatalf("second project page = %+v", second)
	}
	for _, item := range append(first.Items, second.Items...) {
		if item.ProjectID != projectA.ID {
			t.Fatalf("project scope leaked %+v", item)
		}
	}

	if _, err := convRepo.ListPage(ctx, ConversationPageFilter{Scope: ConversationPageProject, ProjectID: projectB.ID, Cursor: first.NextCursor, Limit: 10}); !errors.Is(err, ErrInvalidConversationCursor) {
		t.Fatalf("foreign cursor error = %v, want ErrInvalidConversationCursor", err)
	}
}

func TestConversationRepoPageSearchUsesDisplayTitle(t *testing.T) {
	db := newTestDB(t)
	convRepo := NewConversationRepo(db)
	msgRepo := NewMessageRepo(db)
	ctx := context.Background()
	base := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	createConversationPageFixture(t, db, convRepo, "manual", "季度报告", "", false, false, base)
	createConversationPageFixture(t, db, convRepo, "placeholder", "新对话", "", false, false, base.Add(time.Minute))
	createConversationPageFixture(t, db, convRepo, "archived", "季度报告旧版", "", false, true, base.Add(2*time.Minute))

	message := &Message{ConversationID: "placeholder", Role: RoleUser, Status: StatusDone}
	if err := msgRepo.Create(ctx, message); err != nil {
		t.Fatal(err)
	}
	if err := msgRepo.AppendPart(ctx, &MessagePart{MessageID: message.ID, Type: PartText, Content: "隐藏历史关键词"}); err != nil {
		t.Fatal(err)
	}

	for query, wantID := range map[string]string{"季度": "manual", "隐藏历史": "placeholder"} {
		page, err := convRepo.ListPage(ctx, ConversationPageFilter{Scope: ConversationPageSearch, Query: query, Limit: 10})
		if err != nil {
			t.Fatalf("search %q: %v", query, err)
		}
		if len(page.Items) != 1 || page.Items[0].ID != wantID {
			t.Fatalf("search %q = %+v, want %s", query, page.Items, wantID)
		}
	}
}

func TestConversationRepoRecentVisibleFiltersClosedProjects(t *testing.T) {
	db := newTestDB(t)
	convRepo := NewConversationRepo(db)
	projectRepo := NewProjectRepo(db)
	ctx := context.Background()
	open, err := projectRepo.Open(ctx, t.TempDir(), "open", "打开项目", "identity-open")
	if err != nil {
		t.Fatal(err)
	}
	closed, err := projectRepo.Open(ctx, t.TempDir(), "closed", "关闭项目", "identity-closed")
	if err != nil {
		t.Fatal(err)
	}
	hidden, err := projectRepo.Open(ctx, t.TempDir(), "hidden", "未授权项目", "identity-hidden")
	if err != nil {
		t.Fatal(err)
	}
	if err := projectRepo.SetClosed(ctx, closed.ID, true); err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	createConversationPageFixture(t, db, convRepo, "standalone", "独立", "", false, false, base)
	createConversationPageFixture(t, db, convRepo, "open-chat", "打开项目对话", open.ID, false, false, base.Add(time.Minute))
	createConversationPageFixture(t, db, convRepo, "closed-chat", "关闭项目对话", closed.ID, false, false, base.Add(2*time.Minute))
	createConversationPageFixture(t, db, convRepo, "unknown-chat", "未知项目对话", hidden.ID, false, false, base.Add(3*time.Minute))

	page, err := convRepo.ListPage(ctx, ConversationPageFilter{Scope: ConversationPageRecentVisible, ProjectIDs: []string{open.ID}, Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].ID != "open-chat" {
		t.Fatalf("recent visible = %+v", page.Items)
	}
}

func TestConversationRepoPageRejectsInvalidRequests(t *testing.T) {
	db := newTestDB(t)
	repo := NewConversationRepo(db)
	ctx := context.Background()
	if _, err := repo.ListPage(ctx, ConversationPageFilter{Scope: ConversationPageDialogues, Limit: MaxConversationPageLimit + 1}); !errors.Is(err, ErrInvalidConversationPage) {
		t.Fatalf("limit error = %v", err)
	}
	if _, err := repo.ListPage(ctx, ConversationPageFilter{Scope: "unknown"}); !errors.Is(err, ErrInvalidConversationPage) {
		t.Fatalf("scope error = %v", err)
	}
	if _, err := repo.ListPage(ctx, ConversationPageFilter{Scope: ConversationPageProject}); !errors.Is(err, ErrInvalidConversationPage) {
		t.Fatalf("project error = %v", err)
	}
	if _, err := repo.ListPage(ctx, ConversationPageFilter{Scope: ConversationPageDialogues, Cursor: "not-base64"}); !errors.Is(err, ErrInvalidConversationCursor) {
		t.Fatalf("cursor error = %v", err)
	}
}

func TestConversationRepoSummaryIncludesLatestTaskState(t *testing.T) {
	db := newTestDB(t)
	repo := NewConversationRepo(db)
	ctx := context.Background()
	base := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	createConversationPageFixture(t, db, repo, "completed", "已完成", "", false, false, base)
	createConversationPageFixture(t, db, repo, "running", "运行中", "", false, false, base.Add(time.Minute))
	createConversationPageFixture(t, db, repo, "empty", "无任务", "", false, false, base.Add(2*time.Minute))

	insertTask := func(id, conversationID, state string, revision int64, updatedAt time.Time) {
		t.Helper()
		_, err := db.SQL.Exec(`INSERT INTO conversation_tasks
			(id, conversation_id, original_message_id, original_run_id, title, objective, source, source_id, state, revision, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, 'chat', ?, ?, ?, ?, ?)`,
			id, conversationID, "message-"+id, "run-"+id, id, id, id, state, revision, updatedAt, updatedAt)
		if err != nil {
			t.Fatalf("insert task %s: %v", id, err)
		}
	}
	insertTask("task-old", "completed", string(ConversationTaskCompleted), 3, base)
	insertTask("task-latest", "completed", string(ConversationTaskCompleted), 4, base.Add(time.Minute))
	insertTask("task-running", "running", string(ConversationTaskRunning), 7, base)

	page, err := repo.ListPage(ctx, ConversationPageFilter{Scope: ConversationPageDialogues, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	byID := make(map[string]Conversation, len(page.Items))
	for _, item := range page.Items {
		byID[item.ID] = item
	}
	if got := byID["completed"]; got.LatestTaskID != "task-latest" || got.LatestTaskStatus != string(ConversationTaskCompleted) || got.LatestTaskRevision != 4 {
		t.Fatalf("completed summary = %+v", got)
	}
	if got := byID["running"]; got.LatestTaskID != "task-running" || got.LatestTaskStatus != string(ConversationTaskRunning) || got.LatestTaskRevision != 7 {
		t.Fatalf("running summary = %+v", got)
	}
	if got := byID["empty"]; got.LatestTaskID != "" || got.LatestTaskStatus != "" || got.LatestTaskRevision != 0 {
		t.Fatalf("empty summary = %+v", got)
	}
}
