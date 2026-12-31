package main

import (
	"context"
	"embed"
	"encoding/json"
	"flag"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"sub2api-video-bridge/internal/artship"
	"sub2api-video-bridge/internal/core"
)

//go:embed web/dist
var web embed.FS

func main() {
	path := flag.String("config", "/app/config/bridge.json", "配置文件")
	migrate := flag.Bool("migrate", false, "执行迁移后退出")
	drain := flag.Bool("drain", false, "停止接单，检查是否仍有未结订单")
	flag.Parse()
	var cfg core.Config
	raw, e := os.ReadFile(*path)
	if e != nil || json.Unmarshal(raw, &cfg) != nil {
		log.Fatal("无法读取配置文件")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	assets, _ := fs.Sub(web, "web/dist")
	a, e := core.New(ctx, cfg, artship.New(), assets)
	if e != nil {
		log.Fatal(e)
	}
	defer a.Close()
	if *migrate {
		if e = a.Migrate(ctx); e != nil {
			log.Fatalf("数据库迁移失败 (%T)", e)
		}
		return
	}
	if *drain {
		if e = a.Drain(ctx); e != nil {
			log.Fatal("请核实数据库和未结订单，暂时无法停机")
		}
		return
	}
	if e = a.Health(ctx); e != nil {
		log.Fatal("数据库检查失败，请先迁移")
	}
	if cfg.Listen == "" {
		cfg.Listen = ":8090"
	}
	srv := http.Server{Addr: cfg.Listen, Handler: a.Handler(), ReadHeaderTimeout: 8 * time.Second, ReadTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second, WriteTimeout: 12 * time.Minute, MaxHeaderBytes: 64 << 10}
	go a.Run(ctx)
	done := make(chan struct{})
	go func() {
		<-ctx.Done()
		timeout, cancel := context.WithTimeout(context.Background(), 140*time.Second)
		defer cancel()
		_ = srv.Shutdown(timeout)
		close(done)
	}()
	if e = srv.ListenAndServe(); e != http.ErrServerClosed {
		log.Fatal("无法启动服务")
	}
	<-done
}
