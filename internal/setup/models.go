package setup

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"time"
)

// Efforts are kiro-cli's --effort values from `kiro-cli chat --help`
// (task-1-v4 P3: --list-models does not list efforts). "" is the default.
var Efforts = []string{"low", "medium", "high", "xhigh", "max"}

// Model is one entry of `kiro-cli chat --list-models --format json`.
type Model struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// modelIDRE is what the Kiro executor accepts for --model.
var modelIDRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)

// ListModels asks kiro-cli for the models the owner's account can use.
func (s *Service) ListModels(ctx context.Context, real string) ([]Model, error) {
	res, err := s.run(ctx, time.Minute, s.cfg.Home, real, []string{"chat", "--list-models", "--format", "json"}, s.envFor(Kiro))
	if err != nil {
		return nil, err
	}
	if res.Exit != 0 {
		return nil, errors.New("setup: kiro-cli --list-models failed")
	}
	return parseModels([]byte(res.Stdout))
}

// parseModels reads the JSON list: a top-level array, or the first array
// of model objects inside an object. Entries without a usable model_id are
// dropped.
func parseModels(b []byte) ([]Model, error) {
	var raw any
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil, errors.New("setup: --list-models did not print JSON")
	}
	list, ok := raw.([]any)
	if obj, isObj := raw.(map[string]any); isObj {
		for _, v := range obj {
			if l, isList := v.([]any); isList && len(l) > 0 {
				if m, isMap := l[0].(map[string]any); isMap && m["model_id"] != nil {
					list, ok = l, true
					break
				}
			}
		}
	}
	if !ok {
		return nil, errors.New("setup: --list-models printed no model list")
	}
	var out []Model
	for _, e := range list {
		m, isMap := e.(map[string]any)
		if !isMap {
			continue
		}
		id, _ := m["model_id"].(string)
		if !modelIDRE.MatchString(id) {
			continue
		}
		name, _ := m["model_name"].(string)
		if name == "" {
			name = id
		}
		desc, _ := m["description"].(string)
		out = append(out, Model{ID: id, Name: oneLine(name, 80), Description: oneLine(desc, 160)})
	}
	return out, nil
}

func validEffort(e string) bool {
	if e == "" {
		return true
	}
	for _, v := range Efforts {
		if v == e {
			return true
		}
	}
	return false
}
