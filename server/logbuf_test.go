package main

import (
	"sync"
	"testing"
)

// TestLogBuffer 验证日志容量裁剪、最新在前、清空与并发安全。
func TestLogBuffer(t *testing.T) {
	b := NewLogBuffer(3)
	b.Add("info", "one")
	b.Add("warn", "two %d", 2)
	b.Add("error", "three")
	b.Add("info", "four")
	entries := b.Entries()
	if len(entries) != 3 {
		t.Fatalf("len = %d, want 3", len(entries))
	}
	if entries[0].Message != "four" || entries[1].Message != "three" || entries[2].Message != "two 2" {
		t.Fatalf("顺序或内容错误: %+v", entries)
	}
	if entries[1].Level != "error" {
		t.Fatalf("level = %q, want error", entries[1].Level)
	}
	b.Clear()
	if len(b.Entries()) != 0 {
		t.Fatal("Clear 后仍存在日志")
	}

	concurrent := NewLogBuffer(5)
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			concurrent.Add("info", "msg-%d", n)
		}(i)
	}
	wg.Wait()
	if got := len(concurrent.Entries()); got != 5 {
		t.Fatalf("并发写入后 len = %d, want 5", got)
	}
}
