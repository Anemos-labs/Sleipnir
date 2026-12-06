package settings

import (
	"net/http"
	"strings"

	"github.com/anemos-labs/sleipnir/internal/config"
	"github.com/anemos-labs/sleipnir/internal/review"
	"github.com/anemos-labs/sleipnir/internal/web"
	"github.com/anemos-labs/sleipnir/internal/web/wire"
)

// registerReview adds the routes of the command review card of Settings › Permissions & trust: the reviewer's level, model, reasoning
// and threshold, kept in the user's configuration for the sessions started afterwards.
func (s *service) registerReview() {
	s.srv.HandleFunc("GET /api/review", s.handleReview, web.RouteOpts{})
	s.srv.HandleFunc("POST /api/review", s.handleReviewSave, web.RouteOpts{MaxBody: 8 << 10})
}

// reviewView is the command reviewer as the user's configuration saves it.
func (s *service) reviewView() (wire.ReviewView, error) {
	cfg, _, err := s.savedLoad(nil)
	if err != nil {
		return wire.ReviewView{}, err
	}
	r := cfg.Permissions.Review
	level := strings.ToLower(r.Level)
	if level == "" {
		level = review.LevelOff
	}
	return wire.ReviewView{Saved: wire.CommandReview{Level: level, Model: r.Model, Reasoning: r.Reasoning, Threshold: r.Threshold},
		File: s.display(config.UserConfigPath(s.o.Home))}, nil
}

// handleReview is GET /api/review.
func (s *service) handleReview(w http.ResponseWriter, r *http.Request) {
	v, err := s.reviewView()
	if err != nil {
		reply(w, nil, fail(http.StatusUnprocessableEntity, "config_invalid", "the configuration does not load: see `sleipnir config`"))
		return
	}
	reply(w, v, nil)
}

// handleReviewSave is POST /api/review: keep the command reviewer as given in the user's configuration (permissions.review, every key,
// an empty or default one removed). A level other than off, risky or all, a threshold outside (0, 1] or a model that is not
// provider/model is refused.
func (s *service) handleReviewSave(w http.ResponseWriter, r *http.Request) {
	var req wire.CommandReview
	if !web.DecodeJSON(w, r, &req) {
		return
	}
	level := strings.ToLower(strings.TrimSpace(req.Level))
	model := strings.TrimSpace(req.Model)
	okLevel := level == "" || level == review.LevelOff || level == review.LevelRisky || level == review.LevelAll
	if !okLevel || req.Threshold < 0 || req.Threshold > 1 || model != "" && (!strings.Contains(model, "/") || strings.ContainsAny(model, " \t\r\n")) {
		reply(w, nil, fail(http.StatusBadRequest, "bad_request", "the level is off, risky or all, the threshold above 0 and at most 1, and the model provider/model"))
		return
	}
	patch := map[string]any{"level": nil, "model": nil, "reasoning": nil, "threshold": nil}
	if level != "" && level != review.LevelOff {
		patch["level"] = level
	}
	if model != "" {
		patch["model"] = model
	}
	if req.Reasoning {
		patch["reasoning"] = true
	}
	if req.Threshold > 0 && req.Threshold != review.DefaultThreshold {
		patch["threshold"] = req.Threshold
	}
	path := config.UserConfigPath(s.o.Home)
	if err := config.Save(path, map[string]any{"permissions": map[string]any{"review": patch}}); err != nil {
		web.Logf(r, "command review not saved")
		reply(w, nil, fail(http.StatusUnprocessableEntity, "rejected", "your configuration file could not be changed (it does not load: see `sleipnir config`)"))
		return
	}
	web.Logf(r, "command review saved")
	v, err := s.reviewView()
	if err != nil {
		reply(w, nil, fail(http.StatusUnprocessableEntity, "rejected", "saved, but the configuration no longer loads: see `sleipnir config`"))
		return
	}
	reply(w, wire.ReviewSaved{OK: true, View: v}, nil)
}
