package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/ChinoKou/easytier-monitor/internal/app"
)

var version = "dev"

func main() {
	cfgPath := os.Getenv("ETM_CONFIG")
	if cfgPath == "" {
		cfgPath = "config.toml"
	}

	flag.StringVar(&cfgPath, "config", cfgPath, "配置文件路径")
	checkOnly := flag.Bool("check", false, "仅校验配置与派生 EasyTier 实例后退出")
	showVersion := flag.Bool("version", false, "显示版本号")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "Usage: easytier-monitor [--config config.toml] [--check] [--version]")
		flag.PrintDefaults()
	}
	flag.Parse()

	if *showVersion {
		fmt.Println(version)
		return
	}
	if flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var err error
	if *checkOnly {
		err = app.Check(ctx, cfgPath)
	} else {
		err = app.Run(ctx, cfgPath)
	}
	if err != nil {
		log.Fatal(err)
	}
}
