package main

import (
	"context"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/m-sms/m-sms/internal/api"
	"github.com/m-sms/m-sms/internal/store"
	"github.com/m-sms/m-sms/web"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8787", "HTTP listen address")
	dbPath := flag.String("db", "msms.db", "SQLite database path")
	demo := flag.Bool("demo", false, "Seed demo 4G + overseas VoWiFi virtual slots if database is empty")
	flag.Parse()

	st, err := store.Open(*dbPath)
	if err != nil {
		log.Fatalf("[msms] failed to open database %s: %v", *dbPath, err)
	}
	defer st.Close()

	srv := api.NewServer(st, web.DistFS())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	srv.Manager().Start(ctx)
	defer srv.Manager().Stop()

	if *demo {
		if slots, err := st.ListSlots(); err == nil && len(slots) == 0 {
			log.Printf("[msms] --demo enabled: seeding sample 4G + overseas VoWiFi slots")
			if s1, err := srv.Manager().CreateVirtualSlot("4g"); err == nil {
				_, _ = srv.Manager().SimulateIncomingSMS(s1.ID, "10010", "【中国联通】尊敬的用户，您的4G VoLTE 短信通道已就绪，本次测试验证码 659284，5分钟内有效。")
			}
			if s2, err := srv.Manager().CreateVirtualSlot("vowifi"); err == nil {
				_, _ = srv.Manager().SimulateIncomingSMS(s2.ID, "+18005550199", "Your GitHub verification code is 482910. Received over Software VoWiFi (ePDG).")
			}
		}
	}

	httpServer := &http.Server{
		Addr:    *addr,
		Handler: srv.Handler(),
	}

	go func() {
		log.Printf("[msms] M-SMS v0.2.0 (4G + Userspace VoWiFi + PC/SC) listening on http://%s", *addr)
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("[msms] server error: %v", err)
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	<-sigCh

	log.Printf("[msms] shutting down...")
	shutCtx, shutCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutCancel()
	_ = httpServer.Shutdown(shutCtx)
}
