package main

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestUnixSocketListen 验证优先监听 FFOS_APP_SOCKET 指定的 Unix socket。
func TestUnixSocketListen(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "run", "app.sock")
	t.Setenv("FFOS_APP_SOCKET", sock)
	t.Setenv("FFOS_APP_PORT", "")
	ln, err := listenFromEnv()
	if err != nil {
		t.Fatalf("listenFromEnv() error = %v", err)
	}
	defer ln.Close()
	if ln.Addr().Network() != "unix" {
		t.Fatalf("network = %q, want unix", ln.Addr().Network())
	}
	if _, err := os.Stat(sock); err != nil {
		t.Fatalf("socket 文件未创建: %v", err)
	}
	// 再次调用同一个 socket 路径应清理残留并成功监听。
	ln2, err := listenFromEnv()
	if err != nil {
		t.Fatalf("重复 listenFromEnv() error = %v", err)
	}
	_ = ln2.Close()
}

// TestTCPListenLoopback 验证未设置 socket 时只监听 127.0.0.1 端口。
func TestTCPListenLoopback(t *testing.T) {
	t.Setenv("FFOS_APP_SOCKET", "")
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := probe.Addr().(*net.TCPAddr).Port
	_ = probe.Close()
	t.Setenv("FFOS_APP_PORT", itoa(port))
	ln, err := listenFromEnv()
	if err != nil {
		t.Fatalf("listenFromEnv() error = %v", err)
	}
	defer ln.Close()
	addr, ok := ln.Addr().(*net.TCPAddr)
	if !ok || !addr.IP.Equal(net.ParseIP("127.0.0.1")) {
		t.Fatalf("监听地址 = %v, want 127.0.0.1", ln.Addr())
	}
}

// TestListenFromEnvInvalidPort 验证非法端口与默认端口逻辑。
func TestListenFromEnvInvalidPort(t *testing.T) {
	t.Setenv("FFOS_APP_SOCKET", "")
	for _, port := range []string{"abc", "0", "70000", "-1"} {
		t.Setenv("FFOS_APP_PORT", port)
		if ln, err := listenFromEnv(); err == nil {
			_ = ln.Close()
			t.Errorf("非法端口 %q 应返回错误", port)
		}
	}
}

// TestRunWithContextGracefulShutdown 验证服务启动、接口可用与 ctx 取消后的优雅退出。
func TestRunWithContextGracefulShutdown(t *testing.T) {
	dir := t.TempDir()
	sock := filepath.Join(dir, "app.sock")
	t.Setenv("FFOS_APP_SOCKET", sock)
	t.Setenv("FFOS_APP_CONFIG_DIR", filepath.Join(dir, "config"))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- runWithContext(ctx)
	}()

	client := &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", sock)
		},
	}}
	var resp *http.Response
	var err error
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		resp, err = client.Get("http://unix/api/health")
		if err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		cancel()
		t.Fatalf("服务未在预期时间内启动: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("health status = %d", resp.StatusCode)
	}
	var body map[string]string
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if body["status"] != "ok" {
		t.Fatalf("health body = %v", body)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("runWithContext() error = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ctx 取消后服务未退出")
	}
}

// itoa 是测试用的正整数转字符串辅助函数。
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
