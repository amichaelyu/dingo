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

// claudeModel finds the model that answered, in the conversation's file. What Claude Code prints
// counts a whole conversation, with the models of other agents in it.
func claudeModel(out []byte, o Options, id string) (model string) {
	if model = claudeTurn(o, id).Message.Model; model != "" {
		return model
	}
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
func claudeEffort(o Options, id string) string { return claudeTurn(o, id).Effort }

type claudeEntry struct {
	Type, Effort string
	Message      struct{ Model string }
}

// claudeTurn finds the last thing Claude said in a conversation.
func claudeTurn(o Options, id string) (last claudeEntry) {
	if id == "" || o.Home == "" {
		return last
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
				var entry claudeEntry
				if bytes.Contains(line, []byte(`"effort"`)) && json.Unmarshal(line, &entry) == nil &&
					entry.Type == "assistant" && entry.Effort != "" {
					return entry
				}
			}
		}
	}
	return last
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

var (
	agyModelField = regexp.MustCompile(`"model":"([^"]+)"`)
	agyModelName  = regexp.MustCompile(`^(gemini-.+)-(none|low|medium|high|xhigh|max)$`)
)

// agyTurn finds the model of the last answer, which has the effort in its name:
// gemini-4-hydrogen-high.
func agyTurn(o Options, id string) (model, effort string) {
	if id == "" || o.Home == "" {
		return "", ""
	}
	b, err := os.ReadFile(filepath.Join(o.Home, AgyFolder, "brain", id, ".system_generated", "logs", "transcript.jsonl"))
	if err != nil {
		return "", ""
	}
	for _, line := range slices.Backward(bytes.Split(b, []byte("\n"))) {
		if !bytes.Contains(line, []byte(`"source":"MODEL"`)) {
			continue
		}
		if m := agyModelField.FindSubmatch(line); m != nil {
			model = string(m[1])
			break
		}
	}
	if m := agyModelName.FindStringSubmatch(model); m != nil {
		return m[1], m[2]
	}
	return model, ""
}

func agyModel(_ []byte, o Options, id string) string {
	model, _ := agyTurn(o, id)
	return model
}

func agyEffort(o Options, id string) string {
	_, effort := agyTurn(o, id)
	return effort
}

// AgyFolder is where Antigravity keeps its files, in the home folder.
const AgyFolder = ".gemini/antigravity-cli"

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
	} else if strings.HasPrefix(model, "gemini-") {
		for _, word := range strings.Split(model, "-") {
			by += " " + strings.ToUpper(word[:min(1, len(word))]) + word[min(1, len(word)):]
		}
	} else if model != "" {
		by += " (" + model + ")"
	}
	if effort != "" {
		by += ", " + effort + " effort"
	}
	return by
}
