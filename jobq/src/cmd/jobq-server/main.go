package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"arjun118.github.io/jobq/internal/config"
	"arjun118.github.io/jobq/internal/httpapi"
	"arjun118.github.io/jobq/internal/leaser"
	"arjun118.github.io/jobq/internal/logger"
	"arjun118.github.io/jobq/internal/prom"
	"arjun118.github.io/jobq/internal/storage"

	_ "net/http/pprof"
)

func main() {
	// app context
	appCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	promReg := prom.NewRegistry()
	promMetrics := prom.NewMetrics(promReg)
	appLogger := logger.New(os.Stdout)
	cfg := config.Load(appLogger)
	store, err := storage.NewStore(cfg, promMetrics)
	if err != nil {
		appLogger.Fatal().Err(err).Msg("failed to initiate db pool")
	}
	promReg.MustRegister(prom.NewCustomCollector(store.Pool(), 2*time.Second))
	reaperLogger := appLogger.With().Str("component", "reaper").Logger()
	reaper := leaser.NewReaper(store, time.Duration(cfg.ReaperPollDuration)*time.Second, reaperLogger, promMetrics)

	reaperDone := make(chan struct{})
	go func() {
		defer close(reaperDone)
		reaper.Start(appCtx)
	}()

	server := httpapi.NewServer(appLogger, store, cfg, promMetrics, promReg)
	httpServer := http.Server{Addr: ":8080", Handler: server}
	appLogger.Info().Msg("starting server...")

	serverErr := make(chan error, 1)

	go func() {
		err := httpServer.ListenAndServe()
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErr <- err
		}
	}()

	//start profile server
	pprofHttpServer := http.Server{Addr: ":6060", Handler: http.DefaultServeMux}
	pprofActivated := os.Getenv("PPROF_SERVER")
	if pprofActivated == "1" {
		go func() {
			appLogger.Info().Msg("Starting profile server on localhost:6060")
			if err := pprofHttpServer.ListenAndServe(); err != nil {
				appLogger.Error().Err(err).Msg("Profile server error")
			}
		}()
	}
	select {
	case <-appCtx.Done():
		appLogger.Info().Msg("shutdown signal received")
	case err := <-serverErr:
		appLogger.Error().Err(err).Msg("HTTP server failed")
		stop() // on server error ,cancel this so that repear exits
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		appLogger.Error().Err(err).Msg("http server shutdown error")
		if closeErr := httpServer.Close(); closeErr != nil {
			appLogger.Error().Err(closeErr).Msg("http server force-close error")
		}
	}
	_ = pprofHttpServer.Shutdown(shutdownCtx)
	// shutdown reaper
	<-reaperDone
	appLogger.Info().Msg("lease reaper shutdown")
	// close db connection
	store.Close()
	appLogger.Info().Msg("db pool closed")
	appLogger.Info().Msg("application shutdown complete")
}
