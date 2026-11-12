package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"arjun118.github.io/jobq/internal/config"
	"arjun118.github.io/jobq/internal/httpapi"
	"arjun118.github.io/jobq/internal/leaser"
	"arjun118.github.io/jobq/internal/logger"
	"arjun118.github.io/jobq/internal/storage"
)

func main() {
	// app context
	appCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	appLogger := logger.New(os.Stdout)
	cfg := config.Load(appLogger)
	store, err := storage.NewStore(cfg)
	if err != nil {
		appLogger.Fatal().Err(err).Msg("failed to initiate db pool")
	}
	reaperLogger := appLogger.With().Str("component", "reaper").Logger()
	reaper := leaser.NewReaper(store, time.Duration(cfg.ReaperPollDuration)*time.Second, reaperLogger)

	reaperDone := make(chan struct{})
	go func() {
		defer close(reaperDone)
		reaper.Start(appCtx)
	}()

	server := httpapi.NewServer(appLogger, store, cfg)
	httpServer := http.Server{Addr: "1:8080", Handler: server}
	fmt.Println("starting server...")

	serverErr := make(chan error, 1)

	go func() {
		err := httpServer.ListenAndServe()
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErr <- err
		}
	}()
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
	// shutdown reaper
	<-reaperDone
	appLogger.Info().Msg("lease reaper shutdown")
	// close db connection
	store.Close()
	appLogger.Info().Msg("db pool closed")
	appLogger.Info().Msg("application shutdown complete")
}
