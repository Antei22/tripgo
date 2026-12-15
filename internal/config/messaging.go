package config

import (
	"fmt"
	"strings"
	"time"
)

type MessagingConfig struct {
	Brokers          []string
	EventsTopic      string
	CommandsTopic    string
	DLQTopic         string
	Group            string
	RequestTimeout   time.Duration
	DeliveryInterval time.Duration
	Workers          int
	BatchSize        int
}

func loadMessaging() (MessagingConfig, error) {
	var cfg MessagingConfig
	for _, field := range []struct {
		name   string
		target *string
	}{
		{"TRIP_EVENTS_TOPIC", &cfg.EventsTopic},
		{"TRIP_COMMANDS_TOPIC", &cfg.CommandsTopic},
		{"TRIP_COMMANDS_DLQ_TOPIC", &cfg.DLQTopic},
		{"CONSUMER_GROUP", &cfg.Group},
	} {
		value, err := requiredString(field.name)
		if err != nil {
			return cfg, err
		}
		*field.target = value
	}
	raw, err := requiredString("BROKER_BROKERS")
	if err != nil {
		return cfg, err
	}
	for _, broker := range strings.Split(raw, ",") {
		broker = strings.TrimSpace(broker)
		if broker == "" {
			return cfg, fmt.Errorf("BROKER_BROKERS contains an empty broker")
		}
		cfg.Brokers = append(cfg.Brokers, broker)
	}
	cfg.RequestTimeout, err = positiveDuration("BROKER_REQUEST_TIMEOUT")
	if err != nil {
		return cfg, err
	}
	cfg.DeliveryInterval, err = positiveDuration("BROKER_DELIVERY_INTERVAL")
	if err != nil {
		return cfg, err
	}
	workers, err := positiveInt32("CONSUMER_WORKERS")
	if err != nil {
		return cfg, err
	}
	batchSize, err := positiveInt32("CONSUMER_BATCH_SIZE")
	if err != nil {
		return cfg, err
	}
	cfg.Workers, cfg.BatchSize = int(workers), int(batchSize)
	return cfg, nil
}
