package agents

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// claudeModel finds the model that wrote most of an answer. Claude Code uses
// smaller ones on the side.
func claudeModel(out []byte, _ Options, _ string) (model string) {
	var res struct {
		Usage map[string]struct {
			Output int `json:"outputTokens"`
		} `json:"modelUsage"`
	}
	json.Unmarshal(out, &res)
	most := -1
	for name, u := range res.Usage {
		if u.Output > most || (u.Output == most && name < model) {
			model, most = name, u.Output
		}
	}
	return model
}

// claudeEffort finds the effort in the conversation's file: Claude Code doesn't print it.
func claudeEffort(o Options, id string) string {
	if id == "" || o.Home == "" {
		return ""
	}
	for _, projects := range []string{"projects", ".claude/projects"} { // its own login, or the owner's
		files, _ := filepath.Glob(filepath.Join(o.Home, projects, "*", id+".jsonl"))
		for _, f := range files {
			b, err := os.ReadFile(f)
			if err != nil {
				continue
			}
			lines := bytes.Split(b, []byte("\n"))
			for _, line := range slices.Backward(lines) {
				var entry struct{ Type, Effort string }
				if bytes.Contains(line, []byte(`"effort"`)) && json.Unmarshal(line, &entry) == nil &&
					entry.Type == "assistant" && entry.Effort != "" {
					return entry.Effort
				}
			}
		}
	}
	return ""
}

var (
	codexModelField  = regexp.MustCompile(`"model":"([^"]+)"`)
	codexEffortField = regexp.MustCompile(`"effort":"([^"]+)"`)
)

func codexModel(_ []byte, o Options, id string) string { return codexTurn(o, id, codexModelField) }

func codexEffort(o Options, id string) string { return codexTurn(o, id, codexEffortField) }

// codexTurn finds a setting of the last turn in the conversation's file: Codex
// doesn't print them.
func codexTurn(o Options, id string, field *regexp.Regexp) (value string) {
	if id == "" || o.Home == "" {
		return ""
	}
	files, _ := filepath.Glob(filepath.Join(o.Home, strings.ReplaceAll(All["codex"].Talks[0], "{id}", id)))
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		for _, line := range bytes.Split(b, []byte("\n")) {
			if bytes.Contains(line, []byte(`"type":"turn_context"`)) {
				value = ""
				if m := field.FindSubmatch(line); m != nil {
					value = string(m[1])
				}
			}
		}
	}
	return value
}

var claudeID = regexp.MustCompile(`^(?:[a-z.]+\.)?claude-([a-z]+)-(\d+)(?:-(\d{1,2}))?(?:-\d{8})?(?:\[\w+\])?$`)

// Signature is how an answer is signed: "Claude Opus 5.6, medium effort",
// "Codex (gpt-6.2-sol), high effort", or without what isn't known.
func Signature(a *Agent, model, effort string) string {
	by := a.Name
	if m := claudeID.FindStringSubmatch(model); m != nil {
		version := m[2]
		if m[3] != "" {
			version += "." + m[3]
		}
		by += " " + strings.ToUpper(m[1][:1]) + m[1][1:] + " " + version
	} else if model != "" {
		by += " (" + model + ")"
	}
	if effort != "" {
		by += ", " + effort + " effort"
	}
	return by
}
