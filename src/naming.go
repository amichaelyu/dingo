package dingo

import (
	"errors"
	"log"
	"regexp"
	"strings"

	"github.com/amichaelyu/dingo/src/people"
)

// requester is how commits name whoever asked. It is "" for an owner, whose
// commits they are, and for people without a name: phone numbers and addresses
// stay out of repos.
func (d *dingo) requester(handle string) string {
	if d.owners[people.HandleKey(handle)] {
		return ""
	}
	return d.people.Called(handle)
}

// Dingo asks people what to call them until they say. Names are only labels,
// in prompts and commits: what someone may do goes by their handle.

const askForName = "By the way, what should I call you?"

// nameLine is how an agent passes on a name that someone gave.
var nameLine = regexp.MustCompile(`(?m)^[ \t]*NAME:[ \t]*(.*?)[ \t]*$\n?`)

const nameNote = `(You don't know the name of whoever sent this. "` + askForName + `" may have been added under your last answer, so this could be their reply. If they say what to call them, end with the line NAME: <name>. Don't ask for it yourself.)

`

// learnName takes the name out of an agent's answer and remembers it, if the
// sender really wrote it. It returns the answer, with a question if the name
// is taken.
func (d *dingo) learnName(sender, answer string, said []string) string {
	m := nameLine.FindStringSubmatch(answer)
	if m == nil {
		return answer
	}
	answer = strings.TrimSpace(nameLine.ReplaceAllString(answer, ""))
	name := people.RealName(m[1])
	if name == "" || !strings.Contains(strings.ToLower(strings.Join(said, "\n")), strings.ToLower(name)) {
		return answer
	}
	switch err := d.people.SetName(sender, name, false); {
	case errors.Is(err, people.ErrNameTaken):
		return strings.TrimSpace(answer + "\n\nI already know a " + name + ", so what else can I call you?")
	case err != nil:
		log.Printf("saving a name: %v", err)
	default:
		log.Printf("%s goes by %s", sender, name)
	}
	return answer
}
