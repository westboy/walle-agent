package services

import (
	"context"
	"testing"

	"walle-agent/internal/storage"
	"walle-agent/internal/workspace"
)

func TestNewConversationReusesEmptyPerScope(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	conversations := storage.NewConversationRepo(db)
	messages := storage.NewMessageRepo(db)
	manager := workspace.NewManager(storage.NewProjectRepo(db), conversations)
	resolver := workspace.NewResolver(conversations, t.TempDir())
	projects := NewProjectService(manager, resolver)
	chat := NewChatService(nil, conversations, messages, resolver)

	project, err := projects.OpenProject(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	projectConversation, err := projects.CreateProjectConversation(project.ID, "p::m", "standard")
	if err != nil {
		t.Fatal(err)
	}
	reusedProject, err := projects.CreateProjectConversation(project.ID, "p::m", "standard")
	if err != nil {
		t.Fatal(err)
	}
	if reusedProject.ID != projectConversation.ID {
		t.Fatalf("project scope created %s, want reuse of %s", reusedProject.ID, projectConversation.ID)
	}
	if reusedProject.ProjectID != project.ID || reusedProject.WorkspaceMode != storage.WorkspaceBound {
		t.Fatalf("reused project conversation = %+v", reusedProject)
	}

	dialogue, err := chat.CreateConversation("p::m", "")
	if err != nil {
		t.Fatal(err)
	}
	reusedDialogue, err := chat.CreateConversation("p::m", "")
	if err != nil {
		t.Fatal(err)
	}
	if reusedDialogue.ID != dialogue.ID {
		t.Fatalf("dialogues scope created %s, want reuse of %s", reusedDialogue.ID, dialogue.ID)
	}
	if dialogue.ID == projectConversation.ID || dialogue.ProjectID != "" {
		t.Fatalf("dialogues scope reused project conversation: %+v", dialogue)
	}

	if err := messages.Create(context.Background(), &storage.Message{ConversationID: dialogue.ID, Role: storage.RoleUser, Status: storage.StatusDone}); err != nil {
		t.Fatal(err)
	}
	next, err := chat.CreateConversation("p::m", "")
	if err != nil {
		t.Fatal(err)
	}
	if next.ID == dialogue.ID {
		t.Fatal("conversation with messages was reused")
	}
}

func TestProjectServiceLifecycle(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	conversations := storage.NewConversationRepo(db)
	manager := workspace.NewManager(storage.NewProjectRepo(db), conversations)
	resolver := workspace.NewResolver(conversations, t.TempDir())
	service := NewProjectService(manager, resolver)

	dir := t.TempDir()
	project, err := service.OpenProject(dir)
	if err != nil {
		t.Fatal(err)
	}
	if project.ID == "" || project.Path == "" {
		t.Fatalf("project = %+v", project)
	}
	if err := service.RenameProject(project.ID, "新名称"); err != nil {
		t.Fatal(err)
	}
	if _, err := service.CreateProjectConversation(project.ID, "p::m", "plan"); err == nil {
		t.Fatal("project conversation accepted non-selectable plan preset")
	}
	if _, err := service.CreateProjectConversation(project.ID, "p::m", "missing-preset"); err == nil {
		t.Fatal("project conversation accepted unknown preset")
	}
	conversation, err := service.CreateProjectConversation(project.ID, "p::m", "standard")
	if err != nil {
		t.Fatal(err)
	}
	if conversation.ProjectID != project.ID || conversation.WorkspaceMode != storage.WorkspaceBound || conversation.EffectiveWorkspace == "" {
		t.Fatalf("project conversation = %+v", conversation)
	}
	unbound := &storage.Conversation{Title: "普通会话", ModelID: "p::m"}
	if err := conversations.Create(context.Background(), unbound); err != nil {
		t.Fatal(err)
	}
	bound, err := service.BindConversationWorkspace(unbound.ID, dir)
	if err != nil {
		t.Fatal(err)
	}
	if bound.WorkspaceMode != storage.WorkspaceBound || bound.EffectiveWorkspace == "" {
		t.Fatalf("bound conversation = %+v", bound)
	}
	if err := service.CloseProject(project.ID); err != nil {
		t.Fatal(err)
	}
	visible, err := service.ListProjects(false)
	if err != nil {
		t.Fatal(err)
	}
	if len(visible) != 0 {
		t.Fatalf("closed project still visible: %+v", visible)
	}
	all, err := service.ListProjects(true)
	if err != nil || len(all) != 1 || !all[0].Closed {
		t.Fatalf("all projects = %+v, err = %v", all, err)
	}
}
