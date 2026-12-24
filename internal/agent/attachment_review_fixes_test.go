package agent

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"walle-agent/internal/provider"
	"walle-agent/internal/storage"
)

// 回归 1：共享字符串引用放大必须在解析期间受字节预算约束，不能先全量拼接再截断。
func TestXlsxSharedStringAmplificationIsBoundedDuringExtraction(t *testing.T) {
	longShared := strings.Repeat("长", 1333) // ~4KB 共享串
	rows := make([]string, 0, 600)
	rowCell := strings.Repeat(`<c t="s"><v>0</v></c>`, 100)
	for i := 0; i < 600; i++ {
		rows = append(rows, "<row>"+rowCell+"</row>")
	}
	raw := buildAttachmentZip(t, map[string]string{
		"xl/sharedStrings.xml":     `<sst><si><t>` + longShared + `</t></si></sst>`,
		"xl/worksheets/sheet1.xml": `<worksheet><sheetData>` + strings.Join(rows, "") + `</sheetData></worksheet>`,
	})
	info, got, err := DecodeAttachment("放大.xlsx", encodeAttachmentBytes(raw))
	if err != nil || info.Delivery != storage.AttachmentDeliveryInline {
		t.Fatalf("inline expected: info=%+v err=%v", info, err)
	}
	if len(got) > maxTextBytes || !strings.HasSuffix(string(got), attachmentTruncateNote) {
		t.Fatalf("expected bounded truncated text <= %d, got len=%d", maxTextBytes, len(got))
	}
}

// 回归 4 & 5：rPh 注音文字不混入；is/t 与 v 按 cellType 分流不串接。
func TestXlsxIgnoresPhoneticRunAndSeparatesInlineFromSharedValue(t *testing.T) {
	raw := buildAttachmentZip(t, map[string]string{
		"xl/sharedStrings.xml": `<sst><si><r><t>漢字</t></r><rPh><t>かんじ</t></rPh></si></sst>`,
		"xl/worksheets/sheet1.xml": `<worksheet><sheetData>
  <row>
    <c r="A1" t="s"><is><t>不应读取</t></is><v>0</v></c>
    <c r="B1" t="inlineStr"><is><t>内联</t><rPh><t>よみ</t></rPh></is><v>999</v></c>
  </row>
</sheetData></worksheet>`,
	})
	_, got, err := DecodeAttachment("注音.xlsx", encodeAttachmentBytes(raw))
	if err != nil {
		t.Fatal(err)
	}
	text := string(got)
	if !strings.Contains(text, "漢字\t内联") || strings.Contains(text, "かんじ") || strings.Contains(text, "よみ") || strings.Contains(text, "999") || strings.Contains(text, "不应读取") {
		t.Fatalf("phonetic/type separation failed: %q", text)
	}
}

// 回归 6：docx 文本框嵌套 w:p 不粘连且保持阅读顺序；pptx 跳过 mc:Fallback 重复分支。
func TestParagraphExtractionHandlesTextBoxNestingAndAlternateContent(t *testing.T) {
	docx := buildAttachmentZip(t, map[string]string{
		"word/document.xml": `<w:document><w:body>
  <w:p><w:r><w:t>before</w:t></w:r><w:txbxContent><w:p><w:r><w:t>BOX1</w:t></w:r></w:p><w:p><w:r><w:t>BOX2</w:t></w:r></w:p></w:txbxContent><w:r><w:t>after</w:t></w:r></w:p>
</w:body></w:document>`,
	})
	_, got, err := DecodeAttachment("文本框.docx", encodeAttachmentBytes(docx))
	if err != nil || string(got) != "before\nBOX1\nBOX2\nafter" {
		t.Fatalf("nested textbox paragraphs = %q err=%v", got, err)
	}

	pptx := buildAttachmentZip(t, map[string]string{
		"ppt/slides/slide1.xml": `<p:sld xmlns:mc="http://schemas.openxmlformats.org/markup-compatibility/2006" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main"><mc:AlternateContent>
  <mc:Choice Requires="a14"><a:p><a:t>ChoiceText</a:t></a:p></mc:Choice>
  <mc:Fallback><a:p><a:t>FallbackText</a:t></a:p></mc:Fallback>
</mc:AlternateContent></p:sld>`,
	})
	_, got, err = DecodeAttachment("分支.pptx", encodeAttachmentBytes(pptx))
	if err != nil || strings.Count(string(got), "ChoiceText") != 1 || strings.Contains(string(got), "FallbackText") {
		t.Fatalf("AlternateContent fallback not skipped: %q err=%v", got, err)
	}
}

func newAttachmentRegistryEngine(t *testing.T) (*Engine, *storage.MessageRepo, *storage.RunRepo, *storage.Conversation, string) {
	t.Helper()
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ctx := t.Context()
	models, err := json.Marshal([]provider.ModelMeta{{ID: "m", ContextWindow: 200000}})
	if err != nil {
		t.Fatal(err)
	}
	providers := storage.NewProviderRepo(db)
	if err := providers.Create(ctx, &storage.Provider{ID: "p", Type: "openai-compatible", Name: "m", BaseURL: "https://example.test/v1", ModelsJSON: string(models), Enabled: true}); err != nil {
		t.Fatal(err)
	}
	registry, err := provider.NewRegistry(providers)
	if err != nil {
		t.Fatal(err)
	}
	conversations := storage.NewConversationRepo(db)
	messages := storage.NewMessageRepo(db)
	runs := storage.NewRunRepo(db, testTaskPolicy())
	conv := &storage.Conversation{Title: "继承", ModelID: "p::m"}
	if err := conversations.Create(ctx, conv); err != nil {
		t.Fatal(err)
	}
	return NewEngine(EngineDeps{Registry: registry, MsgRepo: messages, RunRepo: runs}), messages, runs, conv, attachmentEndpointHash("p|https://example.test/v1")
}

// 回归 3a：自动继承的工作区附件在当前会话未绑定工作区时跳过继承，不阻断纯文本消息。
func TestInheritedWorkspaceAttachmentSkippedWhenWorkspaceUnbound(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	engine, messages, runs, conv, endpoint := newAttachmentRegistryEngine(t)
	ctx := t.Context()

	staged, err := messages.StageAttachment(ctx, conv.ID, storage.AttachmentInfo{
		Name: "包.zip", MediaType: "application/zip", Delivery: storage.AttachmentDeliveryWorkspace,
	}, []byte("PK\x03\x04binary"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runs.Prepare(ctx, storage.PrepareRunInput{
		ConversationID: conv.ID, ModelRef: conv.ModelID, Content: "第一轮带附件",
		AttachmentIDs: []string{staged.ID}, AttachmentEndpointHash: endpoint,
	}); err != nil {
		t.Fatal(err)
	}
	// 第 2 轮纯文本且未绑定工作区：继承候选被跳过并给出提示，不产生待落盘附件。
	turn, err := engine.prepareAttachmentTurn(ctx, conv.ID, "p", "m", "继续聊", nil, false)
	if err != nil {
		t.Fatalf("plain text turn failed: %v", err)
	}
	if turn == nil || len(turn.refs) != 0 {
		t.Fatalf("workspace attachment was inherited on unbound workspace: %+v", turn)
	}
	if turn.input == nil || !strings.Contains(turn.input.Content, "会话未绑定工作区") {
		t.Fatalf("expected skip notice in turn input: %+v", turn)
	}
	if err := deliverWorkspaceAttachments(ctx, "", turn); err != nil {
		t.Fatalf("empty workspace delivery turn should succeed without touching disk: %v", err)
	}

	// 对照：工作区绑定时同一候选会正常继承。
	turnBound, err := engine.prepareAttachmentTurn(ctx, conv.ID, "p", "m", "继续聊", nil, true)
	if err != nil || turnBound == nil || len(turnBound.refs) != 1 {
		t.Fatalf("bound workspace should inherit: %+v err=%v", turnBound, err)
	}
}

// 回归 3b：prepare 落库后工作区交付失败，必须把 Run 标为 failed、助手消息标为 error，不留 running 脏 Run。
func TestStartPreparedDeliveryFailureFinalizesRunAndMessage(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	engine, messages, runs, conv, endpoint := newAttachmentRegistryEngine(t)
	ctx := t.Context()

	staged, err := messages.StageAttachment(ctx, conv.ID, storage.AttachmentInfo{
		Name: "交付.zip", MediaType: "application/zip", Delivery: storage.AttachmentDeliveryWorkspace,
	}, []byte("PK payload"))
	if err != nil {
		t.Fatal(err)
	}
	rec, err := runs.Prepare(ctx, storage.PrepareRunInput{
		ConversationID: conv.ID, ModelRef: conv.ModelID, Content: "带附件",
		AttachmentIDs: []string{staged.ID}, AttachmentEndpointHash: endpoint,
	})
	if err != nil {
		t.Fatal(err)
	}
	file, err := messages.Attachment(ctx, conv.ID, staged.ID)
	if err != nil {
		t.Fatal(err)
	}

	// 制造必然失败的工作区：在目标 workspace 内先放一个名为 .walle 的普通文件使 MkdirAll 失败。
	badWorkspace := t.TempDir()
	if err := os.WriteFile(filepath.Join(badWorkspace, ".walle"), []byte("block"), 0o600); err != nil {
		t.Fatal(err)
	}
	prepared := &PreparedRun{
		RunID: rec.Run.ID, Conversation: conv, UserMessage: rec.UserMessage, AssistantMessage: rec.AssistantMessage,
		Options: RunOptions{
			Workspace: badWorkspace,
			attachment: &attachmentTurn{
				refs:  []storage.RunAttachmentRefInput{{AttachmentID: file.ID}},
				files: map[string]*storage.Attachment{file.ID: file},
			},
		},
	}
	started := false
	_, _, _, err = engine.startPrepared(ctx, nil, prepared, func() {}, &started)
	if err == nil || started {
		t.Fatalf("expected startPrepared failure, started=%v err=%v", started, err)
	}

	gotRun, err := runs.Get(ctx, rec.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotRun.Status != storage.RunFailed || gotRun.FinishedAt == nil {
		t.Fatalf("run not finalized: status=%s finished=%v", gotRun.Status, gotRun.FinishedAt)
	}
	// 直接通过仓储查询助手消息状态。
	history, err := messages.ListByConversation(ctx, conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	foundErr := false
	for _, item := range history {
		if item.Message.ID == rec.AssistantMessage.ID && item.Message.Status == storage.StatusError {
			foundErr = true
		}
		if item.Message.Status == storage.StatusStreaming {
			t.Fatalf("message stuck streaming: %s", item.Message.ID)
		}
	}
	if !foundErr {
		t.Fatalf("assistant message %s not marked error", rec.AssistantMessage.ID)
	}

	// 对照：ValidateWorkspace 在 startPrepared 内失败同样要收尾。
	rec2, err := runs.Prepare(ctx, storage.PrepareRunInput{
		ConversationID: conv.ID, ModelRef: conv.ModelID, Content: "纯文本",
	})
	if err != nil {
		t.Fatal(err)
	}
	p2 := &PreparedRun{
		RunID: rec2.Run.ID, Conversation: conv, UserMessage: rec2.UserMessage, AssistantMessage: rec2.AssistantMessage,
		Options: RunOptions{
			Workspace: badWorkspace,
			attachment: &attachmentTurn{
				refs:  []storage.RunAttachmentRefInput{{AttachmentID: file.ID}},
				files: map[string]*storage.Attachment{file.ID: file},
			},
			ValidateWorkspace: func(context.Context) error { return errors.New("changed") },
		},
	}
	if _, _, _, err := engine.startPrepared(ctx, nil, p2, func() {}, &started); err == nil {
		t.Fatal("expected ValidateWorkspace failure")
	}
	r2, err := runs.Get(ctx, rec2.Run.ID)
	if err != nil || r2.Status != storage.RunFailed {
		t.Fatalf("second run status = %v err=%v", r2, err)
	}
}

// buildFlateMultiPagePDF 构造每页使用独立 FlateDecode 内容流的多页 PDF，验证流式字节预算与单页解压上限。
func buildFlateMultiPagePDF(t *testing.T, rawPages ...string) []byte {
	t.Helper()
	fontNum := 3 + 2*len(rawPages)
	kids := make([]string, len(rawPages))
	objBodies := make(map[int]string, fontNum)
	compressedStreams := make(map[int][]byte, len(rawPages))

	objBodies[1] = "<< /Type /Catalog /Pages 2 0 R >>"
	for i, raw := range rawPages {
		pageNum := 3 + 2*i
		streamNum := pageNum + 1
		kids[i] = fmt.Sprintf("%d 0 R", pageNum)
		objBodies[pageNum] = fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents %d 0 R /Resources << /Font << /F1 %d 0 R >> >> >>", streamNum, fontNum)
		var compressed bytes.Buffer
		zw := zlib.NewWriter(&compressed)
		if _, err := zw.Write([]byte(raw)); err != nil {
			t.Fatal(err)
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		compressedStreams[streamNum] = compressed.Bytes()
	}
	objBodies[2] = fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), len(rawPages))
	objBodies[fontNum] = "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>"

	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	offsets := make([]int, fontNum+1)
	for num := 1; num <= fontNum; num++ {
		offsets[num] = buf.Len()
		if data, ok := compressedStreams[num]; ok {
			fmt.Fprintf(&buf, "%d 0 obj\n<< /Length %d /Filter /FlateDecode >>\nstream\n", num, len(data))
			buf.Write(data)
			buf.WriteString("\nendstream\nendobj\n")
		} else {
			fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, objBodies[num])
		}
	}
	xrefStart := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n0000000000 65535 f \n", fontNum+1)
	for num := 1; num <= fontNum; num++ {
		fmt.Fprintf(&buf, "%010d 00000 n \n", offsets[num])
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", fontNum+1, xrefStart)
	return buf.Bytes()
}

func TestPDFTruncationNoteAndSinglePageFlateBoundInAttachment(t *testing.T) {
	// 1. 多页总文本超过 128 KiB：内联截断并必须带“正文已截断”提示。
	pages := []string{"BT /F1 12 Tf 72 720 Td (Page-One-Header) Tj ET"}
	for i := 0; i < 4; i++ {
		pages = append(pages, "BT /F1 12 Tf 72 720 Td ("+strings.Repeat("B", 40000)+") Tj ET")
	}
	info, got, err := DecodeAttachment("长报告.pdf", encodeAttachmentBytes(buildFlateMultiPagePDF(t, pages...)))
	if err != nil || info.Delivery != storage.AttachmentDeliveryInline {
		t.Fatalf("multi-page PDF should inline: delivery=%s err=%v", info.Delivery, err)
	}
	if len(got) > maxTextBytes || !strings.HasSuffix(string(got), attachmentTruncateNote) || !strings.Contains(string(got), "Page-One-Header") {
		t.Fatalf("expected truncated PDF text with note, len=%d tail=%q", len(got), got[max(0, len(got)-80):])
	}

	// 2. 单页 32 MiB Flate 内容流且只有该页：预检拦截后不内联，回退工作区保留原件，分配量有界。
	onlyHuge := []string{"BT /F1 12 Tf 72 720 Td " + strings.Repeat("(AAAAAAAAAAAAAAAA) Tj ", 32<<20/21) + "ET"}
	hugePDF := buildFlateMultiPagePDF(t, onlyHuge...)
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	info, got, err = DecodeAttachment("巨型单页.pdf", encodeAttachmentBytes(hugePDF))
	runtime.ReadMemStats(&after)
	if err != nil || info.Delivery != storage.AttachmentDeliveryWorkspace || !bytes.Equal(got, hugePDF) {
		t.Fatalf("oversized single page should fall back to workspace delivery: delivery=%s err=%v", info.Delivery, err)
	}
	if alloc := after.TotalAlloc - before.TotalAlloc; alloc > 64<<20 {
		t.Fatalf("single-page Flate amplification in DecodeAttachment: TotalAlloc delta=%d", alloc)
	}

	// 3. 第 1 页正常 + 第 2 页超大流：抽取第 1 页并明确标注截断，不物化第 2 页大流。
	info, got, err = DecodeAttachment("混合.pdf", encodeAttachmentBytes(buildFlateMultiPagePDF(t, pages[0], onlyHuge[0])))
	if err != nil || info.Delivery != storage.AttachmentDeliveryInline || !strings.Contains(string(got), "Page-One-Header") || !strings.HasSuffix(string(got), attachmentTruncateNote) {
		t.Fatalf("page1 + oversized page2 should inline page1 with note: delivery=%s tail=%q err=%v", info.Delivery, got[max(0, len(got)-60):], err)
	}
}
