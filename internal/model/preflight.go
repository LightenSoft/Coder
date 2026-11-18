package model

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/ubpat16/coder/internal/config"
)

const modelPreflightTimeout = 2 * time.Second

// Preflight checks that an LM Studio model is visible through its
// OpenAI-compatible model-list endpoint before the agent can execute tools.
// Other providers are left unchanged because their model-list semantics vary.
func Preflight(ctx context.Context, cfg config.ModelConfig) error {
	if cfg.Provider != "lm_studio" {
		return nil
	}

	modelID := strings.TrimSpace(cfg.Model)
	if modelID == "" {
		return fmt.Errorf("no LM Studio model is configured; set model.model in ~/.coder/config.toml")
	}

	client := &http.Client{Timeout: modelPreflightTimeout}
	ids, err := listModelsWithAPIKey(ctx, client, cfg.BaseURL, cfg.APIKey)
	if err != nil {
		return fmt.Errorf("cannot verify the configured LM Studio model at %s: %w; make sure the local server is running with `lms server start`", strings.TrimRight(cfg.BaseURL, "/"), err)
	}
	if len(ids) == 0 {
		return fmt.Errorf("LM Studio reports no models available at %s; load %q in LM Studio or run `lms load <model-key>`, then retry", strings.TrimRight(cfg.BaseURL, "/"), modelID)
	}
	for _, id := range ids {
		if strings.EqualFold(strings.TrimSpace(id), modelID) {
			return nil
		}
	}

	available := strings.Join(ids, ", ")
	if len(available) > 400 {
		available = available[:400] + "…"
	}
	return fmt.Errorf("configured LM Studio model %q is not available at %s (available models: %s); load the configured model or update model.model", modelID, strings.TrimRight(cfg.BaseURL, "/"), available)
}
