package main

import (
	"fmt"
	"log"
	"sync"
	"time"
)

// LogEntry 是一条运行日志，Time 使用 RFC3339 格式便于页面直接显示。
type LogEntry struct {
	Time    string `json:"time"`
	Level   string `json:"level"`
	Message string `json:"message"`
}

// LogBuffer 是线程安全的内存环形日志缓冲，最多保留 max 条记录。
type LogBuffer struct {
	mu      sync.Mutex
	entries []LogEntry
	max     int
}

// NewLogBuffer 创建日志缓冲；max<=0 时使用 100。
func NewLogBuffer(max int) *LogBuffer {
	if max <= 0 {
		max = 100
	}
	return &LogBuffer{entries: make([]LogEntry, 0, max), max: max}
}

// Add 追加一条日志并同时输出到标准日志；超过容量时丢弃最旧记录。
func (b *LogBuffer) Add(level, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	entry := LogEntry{
		Time:    time.Now().Format(time.RFC3339),
		Level:   level,
		Message: msg,
	}
	b.mu.Lock()
	b.entries = append(b.entries, entry)
	if len(b.entries) > b.max {
		// 复制到新切片，避免长期持有旧底层数组造成内存泄漏；保留最新 max 条。
		trimmed := make([]LogEntry, b.max)
		copy(trimmed, b.entries[len(b.entries)-b.max:])
		b.entries = trimmed
	}
	b.mu.Unlock()
	log.Printf("[%s] %s", level, msg)
}

// Entries 返回日志副本（最新在前），调用方可安全遍历。
func (b *LogBuffer) Entries() []LogEntry {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]LogEntry, 0, len(b.entries))
	for i := len(b.entries) - 1; i >= 0; i-- {
		out = append(out, b.entries[i])
	}
	return out
}

// Clear 清空全部日志。
func (b *LogBuffer) Clear() {
	b.mu.Lock()
	b.entries = b.entries[:0]
	b.mu.Unlock()
}
