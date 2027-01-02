package work

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// AccountEmail is the email that an account of an agent is signed in with, or that this
// Mac's login is if name is empty. It is empty if that isn't known. Each agent notes it
// down in its own way.
func (w *Worker) AccountEmail(agent, name string) string {
	switch agent {
	case "claude":
		home := w.Home
		if name != "" {
			home = w.accountDir(agent, name)
		}
		var c struct {
			Account struct {
				Email string `json:"emailAddress"`
			} `json:"oauthAccount"`
		}
		b, err := os.ReadFile(filepath.Join(home, ".claude.json"))
		if err != nil || json.Unmarshal(b, &c) != nil {
			return ""
		}
		return c.Account.Email
	case "codex":
		var c struct {
			Tokens struct {
				ID string `json:"id_token"`
			} `json:"tokens"`
		}
		b, err := os.ReadFile(filepath.Join(w.AgentHome(agent, name, true), "auth.json"))
		if err != nil || json.Unmarshal(b, &c) != nil {
			return ""
		}
		parts := strings.Split(c.Tokens.ID, ".")
		if len(parts) != 3 {
			return ""
		}
		var claims struct {
			Email string `json:"email"`
		}
		if b, err = base64.RawURLEncoding.DecodeString(parts[1]); err != nil || json.Unmarshal(b, &claims) != nil {
			return ""
		}
		return claims.Email
	case "agy":
		var b []byte
		var err error
		if name != "" {
			b, err = readAgyLogin(w.accountDir(agent, name))
		} else {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			b, err = w.agyLogin(ctx)
		}
		var l struct {
			Email string `json:"id_token_email"`
		}
		if err != nil || json.Unmarshal(b, &l) != nil {
			return ""
		}
		return l.Email
	}
	return ""
}
