// Package heartbeat checks in with an outside monitor (Healthchecks.io, Dead Man's Snitch)
// after a good run. The monitor raises the alarm when check-ins stop.
package heartbeat

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/jai/gchat-mentions/internal/config"
)

// Environment keys that hold each job's check-in URL.
const (
	UrgentURLKey = "HEARTBEAT_URGENT_URL"
	DigestURLKey = "HEARTBEAT_DIGEST_URL"
)

const (
	attempts       = 3
	attemptTimeout = 10 * time.Second
)

// URL returns the check-in URL stored under key, or "" when that heartbeat is off.
func URL(cfg config.HeartbeatConfig, key string) (string, error) {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v, nil
	}
	kv, err := config.ReadEnvFile(cfg.EnvFile)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(kv[key]), nil
}

// Ping checks in at target. Errors never include target, because the URL is a secret.
func Ping(ctx context.Context, client *http.Client, target string, retryDelay time.Duration) error {
	var err error
	for attempt := range attempts {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return err
			case <-time.After(retryDelay):
			}
		}
		if err = pingOnce(ctx, client, target); err == nil {
			return nil
		}
	}
	return err
}

func pingOnce(ctx context.Context, client *http.Client, target string) error {
	ctx, cancel := context.WithTimeout(ctx, attemptTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return errors.New("invalid heartbeat URL")
	}
	req.Header.Set("User-Agent", "gchat-mentions/heartbeat")
	resp, err := client.Do(req)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		return fmt.Errorf("network: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256))
	if err != nil {
		return fmt.Errorf("read response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	// Healthchecks.io answers 200 for a check it does not know, and says so only in the body.
	if strings.Contains(string(body), "not found") {
		return errors.New("the monitor does not know this check")
	}
	return nil
}
