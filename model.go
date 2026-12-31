package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// claudeModel finds the model that wrote most of an answer. Claude Code uses
// smaller ones on the side.
func claudeModel(out []byte, _ options, _ string) (model string) {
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

var codexModelField = regexp.MustCompile(`"model":"([^"]+)"`)

// codexModel finds the model in the conversation's file: Codex doesn't print it.
func codexModel(_ []byte, o options, id string) (model string) {
	if id == "" || o.home == "" {
		return ""
	}
	files, _ := filepath.Glob(filepath.Join(o.home, strings.ReplaceAll(agents["codex"].talks[0], "{id}", id)))
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		for _, line := range bytes.Split(b, []byte("\n")) {
			if bytes.Contains(line, []byte(`"type":"turn_context"`)) {
				if m := codexModelField.FindSubmatch(line); m != nil {
					model = string(m[1]) // the last turn's
				}
			}
		}
	}
	return model
}

var claudeID = regexp.MustCompile(`^(?:[a-z.]+\.)?claude-([a-z]+)-(\d+)(?:-(\d{1,2}))?(?:-\d{8})?(?:\[\w+\])?$`)

// signature is how an answer is signed: "Claude Opus 5.6", "Codex (gpt-6.2-sol)",
// or only the agent's name if the model isn't known.
func signature(a *agent, model string) string {
	if model == "" {
		return a.name
	}
	if m := claudeID.FindStringSubmatch(model); m != nil {
		version := m[2]
		if m[3] != "" {
			version += "." + m[3]
		}
		return a.name + " " + strings.ToUpper(m[1][:1]) + m[1][1:] + " " + version
	}
	return a.name + " (" + model + ")"
}
