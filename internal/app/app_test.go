package app

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChinoKou/easytier-monitor/internal/config"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestWaitForValidConfigReloadsAfterEdit(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")
	if err := config.Init(cfgPath); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var out syncBuffer
	done := make(chan struct{})
	var (
		loaded config.Config
		err    error
	)

	go func() {
		loaded, err = waitForValidConfig(ctx, cfgPath, 20*time.Millisecond, &out)
		close(done)
	}()

	// Wait until the setup prompt is emitted (proving it waited instead of exiting).
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(out.String(), "请编辑该文件") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(out.String(), "请编辑该文件") {
		t.Fatalf("expected setup prompt, got: %q", out.String())
	}

	// Simulate user editing and saving a valid config.toml.
	valid := `
[nodes.node1]
name = "Node 1"
uri = "tcp://node1.example.org:11010"
network_name = "example-net"
`
	if err := os.WriteFile(cfgPath, []byte(valid), 0o600); err != nil {
		t.Fatal(err)
	}

	<-done
	if err != nil {
		t.Fatalf("waitForValidConfig returned error: %v", err)
	}
	if _, ok := loaded.Nodes["node1"]; !ok {
		t.Fatalf("expected node1 after reload, got %+v", loaded.Nodes)
	}
	if !strings.Contains(out.String(), "配置校验通过") {
		t.Fatalf("expected reload success message, got: %q", out.String())
	}
}

func TestWaitForValidConfigCreatesMissingAndExitsOnCancel(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")

	ctx, cancel := context.WithCancel(context.Background())
	var out syncBuffer

	done := make(chan error, 1)
	go func() {
		_, err := waitForValidConfig(ctx, cfgPath, 20*time.Millisecond, &out)
		done <- err
	}()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(out.String(), "已从 Schema 创建默认配置文件") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()

	if err := <-done; err != context.Canceled {
		t.Fatalf("expected context.Canceled on Ctrl+C, got: %v", err)
	}
	if _, err := os.Stat(cfgPath); err != nil {
		t.Fatalf("expected config.toml to be created: %v", err)
	}
}
