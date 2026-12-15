package config

import (
	"fmt"
	"os"
	"strconv"
	"time"
)

type PositionConfig struct {
	CheckInterval  time.Duration
	StaleAfter     time.Duration
	Workers        int
	QueueSize      int
	PushGRPCAddr   string
	RequestTimeout time.Duration
}

func loadPositions() (PositionConfig, error) {
	var cfg PositionConfig
	var err error
	cfg.PushGRPCAddr, err = requiredString("PUSH_GRPC_ADDR")
	if err != nil {
		return cfg, err
	}
	durations := []struct {
		name, fallback string
		target         *time.Duration
	}{
		{"POSITION_CHECK_INTERVAL", "30s", &cfg.CheckInterval},
		{"POSITION_STALE_AFTER", "60s", &cfg.StaleAfter},
		{"PUSH_REQUEST_TIMEOUT", "1s", &cfg.RequestTimeout},
	}
	for _, field := range durations {
		raw := envOrDefault(field.name, field.fallback)
		value, err := time.ParseDuration(raw)
		if err != nil || value <= 0 {
			return cfg, fmt.Errorf("%s must be a positive duration", field.name)
		}
		*field.target = value
	}
	integers := []struct {
		name, fallback string
		target         *int
	}{
		{"POSITION_WORKERS", "4", &cfg.Workers}, {"POSITION_QUEUE_SIZE", "100", &cfg.QueueSize},
	}
	for _, field := range integers {
		value, err := strconv.Atoi(envOrDefault(field.name, field.fallback))
		if err != nil || value <= 0 {
			return cfg, fmt.Errorf("%s must be a positive integer", field.name)
		}
		*field.target = value
	}
	return cfg, nil
}

func envOrDefault(name, fallback string) string {
	if value, exists := os.LookupEnv(name); exists {
		return value
	}
	return fallback
}
