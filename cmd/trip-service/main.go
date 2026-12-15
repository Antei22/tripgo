package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"google.golang.org/grpc"

	"github.com/antei22/tripgo/internal/config"
	"github.com/antei22/tripgo/internal/container"
	"github.com/antei22/tripgo/internal/infra/telemetry"
)

func main() {
	if err := run(); err != nil {
		slog.Error("service stopped with error", "error", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	// Signals initiate shutdown; they do not cancel the workers before draining.
	lifeCtx, cancelLife := context.WithCancel(context.Background())
	defer cancelLife()
	logger, closeTelemetry, err := telemetry.Setup(lifeCtx, cfg.LogLevel)
	if err != nil {
		return fmt.Errorf("setup telemetry: %w", err)
	}
	app, err := container.New(lifeCtx, cfg, logger)
	if err != nil {
		ctx, cancel := context.WithTimeout(lifeCtx, cfg.ShutdownTimeout)
		defer cancel()
		return errors.Join(fmt.Errorf("initialize container: %w", err), closeTelemetry(ctx))
	}
	signalCtx, stopSignals := signal.NotifyContext(lifeCtx, os.Interrupt, syscall.SIGTERM)
	defer stopSignals()
	app.Positions.Start(lifeCtx)
	app.Commands.Start(lifeCtx)
	serverErrors := make(chan error, 2)
	go func() {
		logger.InfoContext(lifeCtx, "gRPC server started", "address", cfg.GRPCAddr)
		err := app.GRPC.Serve(app.GRPCListener)
		if errors.Is(err, grpc.ErrServerStopped) {
			err = nil
		}
		serverErrors <- err
	}()
	go func() {
		logger.InfoContext(lifeCtx, "HTTP server started", "address", cfg.HTTP.Addr)
		err := app.Server.ListenAndServe()
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		serverErrors <- err
	}()
	var serveErr error
	select {
	case serveErr = <-serverErrors:
	case <-signalCtx.Done():
		logger.InfoContext(lifeCtx, "shutdown signal received")
	}
	shutdownCtx, cancel := context.WithTimeout(lifeCtx, cfg.ShutdownTimeout)
	defer cancel()
	shutdownErr := app.Shutdown(shutdownCtx)
	telemetryErr := closeTelemetry(shutdownCtx)
	if shutdownErr != nil {
		logger.ErrorContext(lifeCtx, "shutdown budget exhausted or component failed", "error", shutdownErr)
	} else {
		logger.InfoContext(lifeCtx, "service stopped gracefully")
	}
	return errors.Join(serveErr, shutdownErr, telemetryErr)
}
