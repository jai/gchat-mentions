package urgent

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jai/gchat-mentions/internal/config"
	"github.com/jai/gchat-mentions/internal/gchat"
)

func TestAskSendsOnlyTheQuestion(t *testing.T) {
	t.Setenv("CLOUDFLARE_ACCOUNT_ID", "acct")
	t.Setenv("CLOUDFLARE_API_TOKEN", "token")
	settings, err := ResolveSettings(config.UrgentConfig{
		Override: config.OverrideConfig{Question: "Is this urgent?"},
		Providers: []config.ProviderConfig{
			{Name: "text", Type: "openai-compatible"},
			{Name: "clef", Type: "cloudflare-clef"},
		},
	}, "Alex Doe")
	if err != nil {
		t.Fatal(err)
	}
	const question = "Does this message ask Alex to do something?"
	calls := 0
	client := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		var body struct {
			Questions map[string]config.QuestionConfig `json:"questions"`
		}
		raw, _ := io.ReadAll(req.Body)
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Error(err)
		}
		if len(body.Questions) != 1 || body.Questions["urgent"].Instructions != question {
			t.Errorf("questions = %+v", body.Questions)
		}
		return jsonResponse(200, `{"result":{"answers":{"urgent":{"noul":0.42}}}}`), nil
	})
	msg := gchat.Message{ID: "m", Sender: "Sam", Text: "hello", Time: time.Now()}
	score, err := Ask(t.Context(), question, msg, nil, settings, client, 0)
	if err != nil || score != 0.42 || calls != 1 {
		t.Errorf("score=%v err=%v calls=%d", score, err, calls)
	}

	settings.Providers = settings.Providers[:1]
	if _, err := Ask(t.Context(), question, msg, nil, settings, client, 0); err == nil || !strings.Contains(err.Error(), "provider") {
		t.Errorf("without a decision model: err = %v", err)
	}
}
