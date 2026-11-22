package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"

	"github.com/hornc-greedy/cjx-sandbox/internal/config"
	"github.com/hornc-greedy/cjx-sandbox/internal/ui"
)

// localModel is the model a mode with a model flag runs: the one saved for it,
// or one picked from what the server on its first local port offers.
func localModel(ctx context.Context, a config.Agent, m config.Mode, choose bool) (string, error) {
	if saved := config.SavedModel(a, m); saved != "" && !choose {
		fmt.Printf("Using model %s (run with --select to change)\n", saved)
		return saved, nil
	}
	if !ui.Interactive() {
		return "", fmt.Errorf("mode %s has no model chosen yet, "+
			"run cjx on a terminal to pick one", m.Name)
	}
	models, err := listModels(ctx, m.LocalPorts[0])
	if err != nil {
		return "", err
	}
	idx, err := ui.Pick("Select a model for "+a.Display+" / "+m.Display, models)
	if err != nil {
		return "", err
	}
	config.SaveModel(a, m, models[idx])
	return models[idx], nil
}

// listModels reads the OpenAI-compatible model list that Ollama and LM Studio
// both serve.
func listModels(ctx context.Context, port int) ([]string, error) {
	url := fmt.Sprintf("http://127.0.0.1:%d/v1/models", port)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("no model server answers on 127.0.0.1:%d: %w", port, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", url, resp.Status)
	}
	var list struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		return nil, fmt.Errorf("%s: %w", url, err)
	}
	if len(list.Data) == 0 {
		return nil, fmt.Errorf("the model server on 127.0.0.1:%d has no model yet", port)
	}
	models := make([]string, 0, len(list.Data))
	for _, d := range list.Data {
		models = append(models, d.ID)
	}
	slices.Sort(models)
	return models, nil
}
