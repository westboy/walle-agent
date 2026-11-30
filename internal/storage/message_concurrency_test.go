package storage

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
)

// TestConcurrentAppendPartNoBusy 覆盖持久化并发契约：多连接并发「先读后写」事务
// （AppendPart 的 MAX(seq)+INSERT）不得出现 SQLITE_BUSY。
// 背景：deferred 事务的锁升级不触发 busy handler，并行子智能体并发写消息片时
// 子任务会随机失败；db.go 以 _txlock=immediate 修复，本测试守回归。
func TestConcurrentAppendPartNoBusy(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	convRepo := NewConversationRepo(db)
	msgRepo := NewMessageRepo(db)

	const goroutines, iterations = 4, 10
	var errCount int64
	var wg sync.WaitGroup
	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				conv := &Conversation{Title: fmt.Sprintf("t-%d-%d", g, i), ModelID: "p::m"}
				if err := convRepo.Create(context.Background(), conv); err != nil {
					atomic.AddInt64(&errCount, 1)
					continue
				}
				m := &Message{ConversationID: conv.ID, Role: RoleUser, Status: StatusDone}
				if err := msgRepo.Create(context.Background(), m); err != nil {
					atomic.AddInt64(&errCount, 1)
					continue
				}
				// 同一消息上连续追加片段：MAX(seq) 读-改-写是争用热点
				for k := 0; k < 3; k++ {
					if err := msgRepo.AppendPart(context.Background(), &MessagePart{
						MessageID: m.ID, Type: PartText, Content: fmt.Sprintf("chunk-%d", k),
					}); err != nil {
						atomic.AddInt64(&errCount, 1)
					}
				}
				if _, err := msgRepo.ListByConversation(context.Background(), conv.ID); err != nil {
					atomic.AddInt64(&errCount, 1)
				}
			}
		}(g)
	}
	wg.Wait()

	if n := atomic.LoadInt64(&errCount); n != 0 {
		t.Fatalf("concurrent writes hit %d errors (SQLITE_BUSY regression)", n)
	}
	// 片段序号在并发下仍连续（每消息 3 片）
	convs, err := convRepo.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, conv := range convs {
		msgs, err := msgRepo.ListByConversation(context.Background(), conv.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, mwp := range msgs {
			if len(mwp.Parts) != 3 {
				t.Fatalf("message %s has %d parts, want 3", mwp.Message.ID, len(mwp.Parts))
			}
			for idx, p := range mwp.Parts {
				if p.Seq != idx+1 {
					t.Fatalf("message %s part seq = %d, want %d", mwp.Message.ID, p.Seq, idx+1)
				}
			}
		}
	}
}
