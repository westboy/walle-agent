package builtin

import (
	"errors"
	"testing"
)

func TestReplaceUniqueText(t *testing.T) {
	tests := []struct {
		name           string
		text, old, new string
		want           string
		wantNormalized bool
		wantErr        error
	}{
		{name: "精确 LF 唯一", text: "a\nb\n", old: "a\nb", new: "x\ny", want: "x\ny\n"},
		{name: "CRLF 接受 LF", text: "a\r\nb\r\n", old: "a\nb", new: "x\ny", want: "x\r\ny\r\n", wantNormalized: true},
		{name: "LF 接受 CRLF", text: "a\nb\n", old: "a\r\nb", new: "x\r\ny", want: "x\ny\n", wantNormalized: true},
		{name: "混合文件唯一精确命中", text: "a\r\nb\nc\r\n", old: "b\nc", new: "x\ny", want: "a\r\nx\ny\r\n"},
		{name: "混合等价位置即使精确也拒绝", text: "a\r\nb\r\na\nb\n", old: "a\nb", new: "x", wantErr: errOldTextAmbiguous},
		{name: "LF 开头不留下 CR", text: "a\r\nb\r\n", old: "\nb", new: "", want: "a\r\n", wantNormalized: true},
		{name: "仅换行删除", text: "a\r\nb", old: "\n", new: "", want: "ab", wantNormalized: true},
		{name: "孤立 CR 不归一", text: "a\rb", old: "\r", new: "x", want: "axb"},
		{name: "多字节字符偏移", text: "甲\r\n乙\r\n", old: "甲\n乙", new: "丙\n丁", want: "丙\r\n丁\r\n", wantNormalized: true},
		{name: "重叠候选拒绝", text: "aaa", old: "aa", new: "x", wantErr: errOldTextAmbiguous},
		{name: "多数 CRLF 平移替换", text: "a\nb\r\nc\r\nd", old: "a\nb\r\nc\r\nd", new: "x\ny", want: "x\r\ny"},
		{name: "平票使用首个换行", text: "a\r\nb\nc", old: "a\r\nb\nc", new: "x\ny", want: "x\r\ny"},
		{name: "无末尾换行", text: "a\r\nb", old: "a\nb", new: "x\ny", want: "x\r\ny", wantNormalized: true},
		{name: "无主导换行保留新文本", text: "a", old: "a", new: "x\r\ny", want: "x\r\ny"},
		{name: "未匹配", text: "a\r\nb\r\n", old: "missing", new: "x", wantErr: errOldTextNotFound},
		{name: "空原文", text: "a", old: "", new: "x", wantErr: errOldTextEmpty},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, normalized, err := replaceUniqueText(tt.text, tt.old, tt.new)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("error = %v, want %v", err, tt.wantErr)
			}
			if tt.wantErr != nil {
				return
			}
			if got != tt.want || normalized != tt.wantNormalized {
				t.Fatalf("result = %q, normalized = %v; want %q, %v", got, normalized, tt.want, tt.wantNormalized)
			}
		})
	}
}
