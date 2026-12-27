package storage

import (
	"context"
	"time"
)

const (
	transientSQLiteWriteAttempts = 3
	transientSQLiteWriteBaseWait = 25 * time.Millisecond
)

// retryTransientSQLiteWrite 只重试可证明幂等的完整事务；业务副作用不得放入 fn。
// SQLite 主错误码 5/6 分别表示 BUSY/LOCKED，扩展码通过低 8 位归一。
func retryTransientSQLiteWrite(ctx context.Context, fn func() error) error {
	var err error
	for attempt := 0; attempt < transientSQLiteWriteAttempts; attempt++ {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		err = fn()
		if err == nil {
			return nil
		}
		code, ok := DatabaseErrorCode(err)
		if !ok || code&0xff != 5 && code&0xff != 6 {
			return err
		}
		if attempt == transientSQLiteWriteAttempts-1 {
			return err
		}
		timer := time.NewTimer(time.Duration(1<<attempt) * transientSQLiteWriteBaseWait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	return err
}
