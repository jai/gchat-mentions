package urgent

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jai/gchat-mentions/internal/config"
)

const overrideQuestion = "Is this an urgent message addressed to Alex?"

// overrideDoer answers the main questions with a near miss and the override question with reply.
type overrideDoer struct {
	status int
	reply  string
	asked  int
}

func (d *overrideDoer) Do(req *http.Request) (*http.Response, error) {
	raw, err := io.ReadAll(req.Body)
	if err != nil {
		return nil, err
	}
	if !strings.Contains(string(raw), overrideQuestion) {
		return jsonResponse(200, `{"result":{"answers":{"needs_action":{"noul":0.96},"urgent":{"noul":0.60}}}}`), nil
	}
	d.asked++
	return jsonResponse(d.status, d.reply), nil
}

func TestOverrideQuestion(t *testing.T) {
	t.Setenv("CLOUDFLARE_ACCOUNT_ID", "acct")
	t.Setenv("CLOUDFLARE_API_TOKEN", "token")
	for _, tc := range []struct {
		name, question, reply string
		status, asked         int
		page, failed          bool
	}{
		{name: "at threshold", question: overrideQuestion, status: 200, reply: `{"result":{"answers":{"urgent":{"noul":0.95}}}}`, asked: 1, page: true},
		{name: "below threshold", question: overrideQuestion, status: 200, reply: `{"result":{"answers":{"urgent":{"noul":0.94}}}}`, asked: 1},
		{name: "failed request is an error, not a no", question: overrideQuestion, status: 400, reply: "bad", asked: 1, failed: true},
		{name: "off", question: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			settings, err := ResolveSettings(config.UrgentConfig{
				StateDir:  t.TempDir(),
				Questions: DefaultQuestions("Alex", ""),
				Override:  config.OverrideConfig{Question: tc.question},
				Providers: []config.ProviderConfig{{Type: "cloudflare-clef"}},
			}, "Alex")
			if err != nil {
				t.Fatal(err)
			}
			doer := &overrideDoer{status: tc.status, reply: tc.reply}
			v := ClassifyAll(context.Background(), StatePayload{}, settings, doer, time.Millisecond)
			if got := ShouldEscalate(v, settings.Rule, settings); got != tc.page || doer.asked != tc.asked || (v[0].Error != "") != tc.failed {
				t.Fatalf("page=%v asked=%d verdict=%+v", got, doer.asked, v[0])
			}
		})
	}
}
