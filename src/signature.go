package dingo

import (
	"strings"

	"dingo/src/work"
)

// Answers end with the agent's name, see job.sign. The owner can turn that off
// for a chat, or for every chat without its own setting.

// signatureCommand recognizes "signature off", "signature on" and "signature
// default" for this chat, and "default signature off" for every chat.
func signatureCommand(text string) (setting string, all bool) {
	f := strings.Fields(strings.ToLower(text))
	if len(f) == 3 && f[0] == "default" {
		f, all = f[1:], true
	}
	if len(f) == 2 && f[0] == "signature" && (f[1] == "on" || f[1] == "off" || f[1] == "default" && !all) {
		return f[1], all
	}
	return "", false
}

// signs reports whether answers in a chat are signed.
func (d *dingo) signs(c *work.Chat) bool {
	if c.Signed != "" {
		return c.Signed == "on"
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return !d.st.Unsigned
}

// setSignature sets whether answers in a chat are signed.
func (d *dingo) setSignature(key string, c *work.Chat, setting string) string {
	c.Signed = setting
	if setting == "default" {
		c.Signed = ""
	}
	d.publish(key, c)
	reply := "Too easy. 🐾 I'll leave my signature off in this chat"
	if d.signs(c) {
		reply = "Too easy. 🐾 I'll sign my answers in this chat"
	}
	if c.Signed == "" {
		reply += ", the default"
	}
	return reply + "."
}

func (d *dingo) setDefaultSignature(setting string) string {
	d.mu.Lock()
	d.st.Unsigned = setting == "off"
	d.mu.Unlock()
	d.saveState()
	if setting == "off" {
		return "Too easy. 🐾 I'll leave my signature off, except in chats with their own setting."
	}
	return "Too easy. 🐾 I'll sign my answers, except in chats with their own setting."
}
