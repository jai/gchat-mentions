package urgent

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jai/gchat-mentions/internal/config"
)

// pushSettings configures a service that takes its credentials in the JSON body.
func pushSettings(t *testing.T, env string) *Settings {
	t.Helper()
	path := filepath.Join(t.TempDir(), "push.env")
	if err := os.WriteFile(path, []byte(env), 0o600); err != nil {
		t.Fatal(err)
	}
	settings, err := ResolveSettings(config.UrgentConfig{
		Mode:     "live",
		StateDir: t.TempDir(),
		Escalation: config.EscalationConfig{Webhook: &config.WebhookConfig{
			URL:     "https://push.example.test/messages",
			EnvFile: path,
			IDField: "receipt",
			Payload: map[string]any{
				"token":   "{{env:PUSH_TOKEN}}",
				"message": "{{excerpt}}",
				"nested":  map[string]any{"user": "{{env:PUSH_USER}}"},
			},
			CheckPost: &config.WebhookCheckConfig{
				URL:     "https://push.example.test/validate",
				Payload: map[string]any{"token": "{{env:PUSH_TOKEN}}", "user": "{{env:PUSH_USER}}"},
			},
		}},
	}, "Alice")
	if err != nil {
		t.Fatal(err)
	}
	return settings
}

const pushEnv = "PUSH_TOKEN=tok-123\nPUSH_USER=usr-456\n"

func escalateText(settings *Settings, mode, text string, client HTTPDoer) EscalationInfo {
	rec := VerdictRecord{MessageID: "spaces/A/messages/m1", Sender: "Bob"}
	return Escalate(context.Background(), rec, text, nil, settings, mode, false, utc(11, 0, 0), client, nil, time.Millisecond)
}

func TestWebhookPayloadReadsSecretsFromEnvFile(t *testing.T) {
	var body map[string]any
	client := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		_ = json.NewDecoder(req.Body).Decode(&body)
		return jsonResponse(200, `{"status":1,"receipt":"r-1"}`), nil
	})
	// A chat message that names a secret must not get its value.
	info := escalateText(pushSettings(t, pushEnv), "live", "down {{env:PUSH_USER}} {{sender}}", client)
	if !info.Delivered || info.AlertID != "r-1" {
		t.Fatalf("info: %+v", info)
	}
	nested, _ := body["nested"].(map[string]any)
	if body["token"] != "tok-123" || nested["user"] != "usr-456" || body["message"] != "down {{env:PUSH_USER}} {{sender}}" {
		t.Fatalf("body: %v", body)
	}
}

func TestWebhookSecretsStayOutOfTrialFilesAndErrors(t *testing.T) {
	info := escalateText(pushSettings(t, pushEnv), "dry-run", "down", nil)
	raw, err := os.ReadFile(filepath.Join(info.Dir, "webhook-payload.json"))
	if err != nil || strings.Contains(string(raw), "tok-123") || !strings.Contains(string(raw), "{{env:PUSH_TOKEN}}") {
		t.Fatalf("trial payload: %s %v", raw, err)
	}

	echo := roundTripFunc(func(*http.Request) (*http.Response, error) {
		return jsonResponse(400, "bad token tok-123"), nil
	})
	settings := pushSettings(t, pushEnv)
	info = escalateText(settings, "live", "down", echo)
	if info.Delivered || len(info.Actions) != 1 || info.Actions[0] != "webhook:error:HTTP 400: bad token {{env:PUSH_TOKEN}}" {
		t.Fatalf("actions: %v", info.Actions)
	}
	if err := checkEscalation(context.Background(), settings, echo, time.Millisecond); err == nil || strings.Contains(err.Error(), "tok-123") {
		t.Fatalf("check error: %v", err)
	}
}

func TestMissingPayloadSecretIsNotSent(t *testing.T) {
	client := roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Error("sent a request without credentials")
		return jsonResponse(200, "{}"), nil
	})
	settings := pushSettings(t, "PUSH_TOKEN=tok-123\n")
	if info := escalateText(settings, "live", "down", client); info.Delivered || !strings.Contains(info.Actions[0], "PUSH_USER is not set") {
		t.Fatalf("info: %+v", info)
	}
	if err := checkEscalation(context.Background(), settings, client, time.Millisecond); err == nil {
		t.Fatal("check passed without credentials")
	}
}

func TestCheckPostSendsCredentialsToTheCheckURL(t *testing.T) {
	var url string
	var body map[string]any
	client := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		url = req.URL.String()
		_ = json.NewDecoder(req.Body).Decode(&body)
		return jsonResponse(200, `{"status":1}`), nil
	})
	if err := checkEscalation(context.Background(), pushSettings(t, pushEnv), client, time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if url != "https://push.example.test/validate" || body["token"] != "tok-123" || body["user"] != "usr-456" {
		t.Fatalf("check: %s %v", url, body)
	}
}
