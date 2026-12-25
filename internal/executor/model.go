package executor

import "regexp"

// Model is a model a CLI says the owner's account can use, with the
// thinking efforts the CLI says it takes. Nothing here is written down in
// AgentRelay: Claude Code and Codex are asked each time, so a new model or
// effort shows up by itself.
type Model struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Efforts     []Effort `json:"efforts,omitempty"` // none: the model takes no effort
	// Default is what a run without a model uses. For Claude Code it is an
	// entry of its own whose ID is "".
	Default bool `json:"default,omitempty"`
	// DefaultEffort is what a run without an effort uses, "" when the CLI
	// does not say.
	DefaultEffort string `json:"default_effort,omitempty"`
}

// Effort is one thinking effort of a model.
type Effort struct {
	ID          string `json:"id"`
	Description string `json:"description,omitempty"`
}

var (
	modelID  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/\[\]-]{0,127}$`)
	effortID = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
)

// ValidModel and ValidEffort report whether a value can be handed to a CLI:
// a plain word, never something that reads as a flag.
func ValidModel(s string) bool  { return modelID.MatchString(s) }
func ValidEffort(s string) bool { return effortID.MatchString(s) }

// Takes reports whether the model takes effort e.
func (m Model) Takes(e string) bool {
	for _, x := range m.Efforts {
		if x.ID == e {
			return true
		}
	}
	return false
}
