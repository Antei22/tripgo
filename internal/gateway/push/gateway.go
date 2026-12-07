package push

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
)

type Gateway struct {
	client   *http.Client
	endpoint string
}

// StatusError is distinct from transport errors; no retries are made here.
type StatusError struct{ StatusCode int }

func (e *StatusError) Error() string {
	return fmt.Sprintf("push service returned HTTP %d", e.StatusCode)
}

func New(baseURL string, timeout time.Duration) (*Gateway, error) {
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return nil, fmt.Errorf("invalid PUSH_HTTP_URL %q", baseURL)
	}
	if timeout <= 0 {
		return nil, fmt.Errorf("push timeout must be positive")
	}
	transport := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: timeout, KeepAlive: timeout}).DialContext,
		TLSHandshakeTimeout:   timeout,
		ResponseHeaderTimeout: timeout,
		IdleConnTimeout:       timeout,
	}
	client := &http.Client{Timeout: timeout, Transport: otelhttp.NewTransport(transport)}
	return &Gateway{client: client, endpoint: strings.TrimRight(baseURL, "/") + "/api/v1/push"}, nil
}

func (g *Gateway) RequestPosition(ctx context.Context, driverID, tripID uuid.UUID) error {
	payload := struct {
		RequestID   string            `json:"request_id"`
		RecipientID uuid.UUID         `json:"recipient_id"`
		Kind        string            `json:"kind"`
		Data        map[string]string `json:"data"`
	}{uuid.NewString(), driverID, "REQUEST_POSITION", map[string]string{"trip_id": tripID.String()}}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode push: %w", err)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, g.endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create push request: %w", err)
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := g.client.Do(request)
	if err != nil {
		return fmt.Errorf("send position push: %w", err)
	}
	defer func() { _ = response.Body.Close() }()
	_, drainErr := io.Copy(io.Discard, response.Body)
	if response.StatusCode != http.StatusAccepted {
		return &StatusError{StatusCode: response.StatusCode}
	}
	if drainErr != nil {
		return fmt.Errorf("read push response: %w", drainErr)
	}
	return nil
}

func (g *Gateway) Close() { g.client.CloseIdleConnections() }
