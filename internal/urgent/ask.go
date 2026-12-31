package urgent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jai/gchat-mentions/internal/config"
	"github.com/jai/gchat-mentions/internal/gchat"
)

// Ask puts one plain yes/no question about msg to the first configured decision model and
// returns the score of "yes". recent holds messages of the same conversation.
func Ask(ctx context.Context, question string, msg gchat.Message, recent []gchat.Message, settings *Settings, client HTTPDoer, retryDelay time.Duration) (float64, error) {
	for _, p := range settings.Providers {
		pType := strings.ToLower(strings.TrimSpace(p.Type))
		if pType != "cloudflare-clef" && pType != "typesafe" && (pType != "cloudflare" || !isCloudflareClefModel(p.Model)) {
			continue
		}
		only := *settings
		only.Questions = map[string]config.QuestionConfig{"urgent": {Type: "noul", Instructions: question}}
		only.Override = config.OverrideConfig{}
		state := BuildState(msg, BuildContext(msg, recent, nil), settings.Location)
		v := classifyOne(ctx, state, p, &only, client, retryDelay)
		if v.Error != "" {
			return 0, fmt.Errorf("%s: %s", v.Name, v.Error)
		}
		return *v.UrgentScore, nil
	}
	return 0, errors.New("sort question needs a cloudflare-clef or typesafe provider in urgent.providers")
}
