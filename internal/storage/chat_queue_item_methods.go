package storage

// AttachmentIDs 按持久顺序返回队项附件 ID 的独立副本，供本轮 Run 准备使用。
func (i ChatQueueItem) AttachmentIDs() []string {
	if len(i.Attachments) == 0 {
		return nil
	}
	out := make([]string, len(i.Attachments))
	for idx, a := range i.Attachments {
		out[idx] = a.ID
	}
	return out
}
