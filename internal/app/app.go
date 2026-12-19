package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/ChinoKou/easytier-monitor/internal/api"
	"github.com/ChinoKou/easytier-monitor/internal/collector"
	"github.com/ChinoKou/easytier-monitor/internal/config"
	"github.com/ChinoKou/easytier-monitor/internal/easytier"
	"github.com/ChinoKou/easytier-monitor/internal/probe"
	"github.com/ChinoKou/easytier-monitor/internal/storage"
)

// Check validates config.toml and verifies all derived EasyTier instance configs
// in an isolated temporary directory without affecting a running monitor.
func Check(ctx context.Context, path string) error {
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	tmpDir, err := os.MkdirTemp("", "etm-check-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)

	rt := easytier.DeriveRuntime(cfg, log.Default())
	rt.RuntimeDir = tmpDir
	if _, err := rt.Prepare(ctx); err != nil {
		return err
	}
	fmt.Printf("配置检查通过，共 %d 个节点。\n", len(cfg.Nodes))
	return nil
}

// Run ensures config.toml exists and is valid (waiting interactively for edits
// instead of exiting immediately when unconfigured or invalid), then boots the
// managed easytier-core process, Bun SQLite store, collector, and HTTP API.
func Run(parent context.Context, path string) error {
	cfg, err := waitForValidConfig(parent, path, time.Second, os.Stdout)
	if err != nil {
		if parent.Err() != nil {
			return nil
		}
		return err
	}
	return RunConfig(parent, cfg)
}

func waitForValidConfig(ctx context.Context, path string, pollInterval time.Duration, out io.Writer) (config.Config, error) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		absPath = path
	}

	created := false
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		if err := config.Init(path); err != nil {
			return config.Config{}, err
		}
		created = true
		fmt.Fprintf(out, "已从 Schema 创建默认配置文件：%s\n", absPath)
	}

	var (
		waited   bool
		lastRaw  []byte
		haveLast bool
	)

	for {
		raw, readErr := os.ReadFile(path)
		if readErr != nil {
			if errors.Is(readErr, os.ErrNotExist) && waited {
				// Editor may temporarily unlink during atomic save; keep waiting.
				if err := sleepContext(ctx, pollInterval); err != nil {
					return config.Config{}, err
				}
				continue
			}
			return config.Config{}, readErr
		}

		changed := !haveLast || !bytes.Equal(raw, lastRaw)
		if changed {
			lastRaw = raw
			haveLast = true

			cfg, parseErr := config.Parse(raw, filepath.Dir(absPath))
			if parseErr == nil {
				if waited {
					fmt.Fprintf(out, "配置校验通过（共 %d 个节点），正在启动监控服务...\n", len(cfg.Nodes))
				}
				return cfg, nil
			}
			if !config.IsInvalid(parseErr) {
				return config.Config{}, parseErr
			}

			printEditPrompt(out, absPath, parseErr, created && !waited)
			waited = true
		}

		if err := sleepContext(ctx, pollInterval); err != nil {
			return config.Config{}, err
		}
	}
}

func printEditPrompt(out io.Writer, absPath string, err error, justCreated bool) {
	if errors.Is(err, config.ErrNeedsSetup) {
		if !justCreated {
			fmt.Fprintf(out, "检测到配置文件尚未完成配置：%s\n", absPath)
		}
		fmt.Fprintf(out, "请编辑该文件（将 [nodes.example] 改为你的节点并填写 name 与 uri）并保存，程序将自动加载并启动；按 Ctrl+C 退出。\n")
		return
	}
	fmt.Fprintf(out, "配置文件校验未通过（%s）：%v\n", absPath, err)
	fmt.Fprintf(out, "请修正并保存配置文件，保存后将自动重新加载；按 Ctrl+C 退出。\n")
}

func sleepContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// RunConfig starts the full monitor lifecycle with an already-validated Config.
func RunConfig(parent context.Context, cfg config.Config) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()

	logger := log.Default()

	ln, err := net.Listen("tcp", cfg.Server.Listen)
	if err != nil {
		return fmt.Errorf("listen %s: %w", cfg.Server.Listen, err)
	}
	defer ln.Close()

	rt := easytier.DeriveRuntime(cfg, logger)
	instancePaths, err := rt.Prepare(ctx)
	if err != nil {
		return err
	}

	store, err := storage.Open(ctx, cfg.Storage.Path)
	if err != nil {
		return err
	}
	defer store.Close()

	rpcClient := easytier.NewClient(cfg.EasyTier.RPC)
	defer rpcClient.Close()

	targets := make([]probe.Target, 0, len(cfg.Nodes))
	for _, id := range cfg.SortedNodeIDs() {
		n := cfg.Nodes[id]
		targets = append(targets, probe.Target{
			ID:      id,
			Name:    n.Name,
			Mode:    n.Mode(),
			TCPPing: n.TCPPing,
		})
	}

	prober := &probe.Prober{
		Core:        rpcClient,
		TCP:         probe.NetTCPProber{},
		SourceRules: cfg.Sources,
		Timeout:     cfg.Timeout,
	}

	engine := collector.New(collector.Options{
		Targets:  targets,
		Prober:   prober,
		Repo:     store,
		Interval: cfg.Interval,
		Timeout:  cfg.Timeout,
		Logger:   logger,
	})
	engine.Warm(ctx)

	httpd := api.NewServer(engine, api.Options{AllowOrigin: cfg.Server.AllowOrigin})

	fatal := make(chan error, 2)
	var wg sync.WaitGroup

	wg.Go(func() { fatal <- rt.Run(ctx, instancePaths) })
	wg.Go(func() {
		if err := httpd.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			fatal <- err
		}
	})

	logger.Printf("API listening on %s (%d managed instances)", ln.Addr(), len(instancePaths))

	// Wait for easytier-core's RPC port before launching collectors so cold starts
	// never record spurious connection-refused unknown events.
	wg.Go(func() {
		readyCtx, readyCancel := context.WithTimeout(ctx, 15*time.Second)
		defer readyCancel()
		if err := rt.WaitReady(readyCtx); err != nil {
			if ctx.Err() == nil {
				logger.Printf("easytier-core RPC not ready within 15s (%v); starting probes anyway", err)
			} else {
				return
			}
		}
		engine.Run(ctx)
	})

	var runErr error
	select {
	case runErr = <-fatal:
	case <-ctx.Done():
	}

	cancel()
	_ = rpcClient.Close()

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutdownCancel()
	if err := httpd.Shutdown(shutdownCtx); err != nil {
		_ = httpd.Close()
	}

	wg.Wait()
	if parent.Err() != nil {
		return nil
	}
	return runErr
}
