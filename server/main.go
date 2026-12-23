package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// version 是应用版本号，与 manifest.json 保持一致；构造 User-Agent 时使用。
var version = "0.1.0"

// main 是进程入口：启动失败记录日志并以非 0 退出码退出。
func main() {
	if err := run(); err != nil {
		log.Printf("启动失败: %v", err)
		os.Exit(1)
	}
}

// run 创建信号上下文并运行服务，供 main 调用。
func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return runWithContext(ctx)
}

// runWithContext 完成配置加载、调度器启动、HTTP 服务监听与优雅退出。
// 独立出来便于测试在可控 ctx 下验证启动与关闭流程。
func runWithContext(ctx context.Context) error {
	cfgStore := NewConfigStore()
	cfg, err := cfgStore.Load()
	if err != nil {
		log.Printf("读取配置失败，使用默认配置启动: %v", err)
		cfg = DefaultConfig()
	}
	logs := NewLogBuffer(100)
	sched := NewScheduler(cfg, logs, nil)
	handler := newHandler(cfgStore, sched, logs, filepath.Join(".", "ui"))

	ln, err := listenFromEnv()
	if err != nil {
		return err
	}
	defer ln.Close()
	log.Printf("ffos-ddns-go %s 监听 %s", version, ln.Addr().String())

	schedCtx, schedCancel := context.WithCancel(ctx)
	defer schedCancel()
	schedDone := make(chan struct{})
	go func() {
		defer close(schedDone)
		sched.Start(schedCtx)
	}()

	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.Serve(ln)
	}()

	select {
	case err := <-errCh:
		schedCancel()
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			log.Printf("HTTP 服务关闭失败: %v", err)
		}
		schedCancel()
		select {
		case <-schedDone:
		case <-time.After(5 * time.Second):
			log.Printf("等待调度器退出超时")
		}
		return nil
	}
}

// listenFromEnv 按 ffos 契约选择监听地址：优先 Unix socket，其次 127.0.0.1 端口。
func listenFromEnv() (net.Listener, error) {
	if sock := strings.TrimSpace(os.Getenv("FFOS_APP_SOCKET")); sock != "" {
		dir := filepath.Dir(sock)
		if dir != "" && dir != "." {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return nil, fmt.Errorf("创建 socket 目录失败: %w", err)
			}
		}
		if err := os.Remove(sock); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("清理旧 socket 失败: %w", err)
		}
		return net.Listen("unix", sock)
	}

	port := strings.TrimSpace(os.Getenv("FFOS_APP_PORT"))
	if port == "" {
		port = "18090"
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return nil, fmt.Errorf("FFOS_APP_PORT 非法: %q", port)
	}
	return net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(n))
}
