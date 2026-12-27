package codexapp

import (
	"context"
	"encoding/json"

	"agentrelay/internal/executor"
)

// maxModelPages bounds model/list's pages.
const maxModelPages = 10

// Models are the models app-server lists for the owner's account (the ones
// its own picker shows), read with call on an initialized connection. configModel and
// configEffort are the owner's configured ones (config/read): what a run
// without a model uses, marked Default. Without a configured model it is
// the one Codex marks.
func Models(ctx context.Context, call func(ctx context.Context, method string, params any) (json.RawMessage, error), configModel, configEffort string) ([]executor.Model, error) {
	var out []executor.Model
	cursor := ""
	for page := 0; page < maxModelPages; page++ {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		raw, err := call(ctx, "model/list", params)
		if err != nil {
			return nil, err
		}
		var res struct {
			Data []struct {
				ID          string `json:"id"`
				Model       string `json:"model"`
				DisplayName string `json:"displayName"`
				Description string `json:"description"`
				Hidden      bool   `json:"hidden"`
				IsDefault   bool   `json:"isDefault"`
				Default     string `json:"defaultReasoningEffort"`
				Efforts     []struct {
					Effort      string `json:"reasoningEffort"`
					Description string `json:"description"`
				} `json:"supportedReasoningEfforts"`
			} `json:"data"`
			NextCursor *string `json:"nextCursor"`
		}
		if err := json.Unmarshal(raw, &res); err != nil {
			return nil, err
		}
		for _, d := range res.Data {
			id := d.Model
			if id == "" {
				id = d.ID
			}
			if !executor.ValidModel(id) || d.Hidden && id != configModel {
				continue
			}
			m := executor.Model{ID: id, Name: d.DisplayName, Description: d.Description, Default: d.IsDefault, DefaultEffort: d.Default}
			if m.Name == "" {
				m.Name = id
			}
			if configModel != "" {
				m.Default = id == configModel
			}
			for _, e := range d.Efforts {
				if executor.ValidEffort(e.Effort) {
					m.Efforts = append(m.Efforts, executor.Effort{ID: e.Effort, Description: e.Description})
				}
			}
			// The configured effort goes for every model that takes it.
			if m.Takes(configEffort) {
				m.DefaultEffort = configEffort
			}
			out = append(out, m)
		}
		if res.NextCursor == nil || *res.NextCursor == "" || *res.NextCursor == cursor {
			break
		}
		cursor = *res.NextCursor
	}
	return out, nil
}

// modelOf is the model and effort of the turn, "" to leave one to Codex.
//
// turn/start's model and effort stay with the thread: a resumed thread runs
// with those of its last turn, not with the owner's default (real runs of
// codex-cli 0.177.4, 2026-12-25). With OwnModel an empty one is therefore
// said in full: the owner's configured model, or the one Codex marks as the
// default, and an effort that model takes.
func (r *run) modelOf(ctx context.Context, check configCheck) (model, effort string) {
	model, effort = r.req.Model, r.req.Effort
	if effort == "" {
		effort = r.e.Effort
	}
	if !r.req.OwnModel || model != "" && effort != "" || r.req.SessionID == "" && model == "" {
		return model, effort // a new thread without a model starts with the owner's default
	}
	if model == "" {
		model = check.Model
	}
	if effort == "" && model == check.Model {
		effort = check.Effort
	}
	if model != "" && effort != "" {
		return model, effort
	}
	list, err := Models(ctx, func(ctx context.Context, method string, params any) (json.RawMessage, error) {
		return r.c.call(ctx, method, params, setupTimeout)
	}, check.Model, check.Effort)
	if err != nil {
		r.e.logf("codexapp: the default model is not known: %v", err)
		return model, effort
	}
	for _, m := range list {
		if m.ID == model || model == "" && m.Default {
			model = m.ID
			if effort == "" {
				effort = m.DefaultEffort
			}
			break
		}
	}
	return model, effort
}
