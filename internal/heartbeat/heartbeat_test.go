package heartbeat

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jai/gchat-mentions/internal/config"
)

func TestPing(t *testing.T) {
	tests := []struct {
		name     string
		statuses []int
		body     string
		wantErr  string
		wantHits int
	}{
		{name: "first try", statuses: []int{200}, body: "OK", wantHits: 1},
		{name: "recovers on retry", statuses: []int{503, 202}, body: "OK", wantHits: 2},
		{name: "gives up", statuses: []int{500, 500, 500}, wantErr: "HTTP 500", wantHits: 3},
		{name: "unknown check answered with 200", statuses: []int{200, 200, 200}, body: "OK (not found)", wantErr: "does not know", wantHits: 3},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			hits := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.statuses[hits])
				hits++
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			err := Ping(context.Background(), srv.Client(), srv.URL+"/secret-id", time.Millisecond)
			if tc.wantErr == "" && err != nil {
				t.Fatalf("Ping: %v", err)
			}
			if tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("Ping error = %v, want %q", err, tc.wantErr)
			}
			if hits != tc.wantHits {
				t.Fatalf("hits = %d, want %d", hits, tc.wantHits)
			}
		})
	}
}

func TestPingErrorHidesURL(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	target := srv.URL + "/secret-id"
	srv.Close()
	err := Ping(context.Background(), http.DefaultClient, target, time.Millisecond)
	if err == nil || strings.Contains(err.Error(), "secret-id") {
		t.Fatalf("error must exist and hide the URL, got %v", err)
	}
}

func TestURL(t *testing.T) {
	t.Setenv(UrgentURLKey, "")
	path := filepath.Join(t.TempDir(), "hb.env")
	if err := os.WriteFile(path, []byte(UrgentURLKey+"=https://monitor.test/a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.HeartbeatConfig{EnvFile: path}
	if got, err := URL(cfg, UrgentURLKey); err != nil || got != "https://monitor.test/a" {
		t.Fatalf("URL = %q, %v", got, err)
	}
	if got, err := URL(cfg, DigestURLKey); err != nil || got != "" {
		t.Fatalf("unset URL = %q, %v; want off", got, err)
	}
}
