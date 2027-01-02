// Package dingo is the program; ../main.go only starts it.
package dingo

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"dingo/src/people"
)

const usage = `usage: dingo <command>
  run                     answer messages
  allow <number> <name>   approve someone
  remove <number>         remove someone's approval
  list                    show who is approved
  where                   show where the owner is, if they share that
  places [from [to]]      show where the owner was, today or on those days
  places sql <select>     ask the database of that, see src/places.go
  places name <name> [time|lat,long] [meters]
                          name a place, where they are now if nothing else is said
  places was <name> <time> [kind]
                          say what a single stay was
  places names            list the named places
  places on|off           keep that, or stop`

// Main runs the command in os.Args.
func Main() {
	log.SetFlags(log.LstdFlags)
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil {
		log.Fatal(err)
	}
	root := filepath.Dir(filepath.Dir(exe))
	if len(os.Args) < 2 {
		fmt.Println(usage)
		os.Exit(2)
	}
	data := filepath.Join(root, "data")
	if err := os.MkdirAll(data, 0o700); err != nil {
		log.Fatal(err)
	}
	people := &people.People{Path: filepath.Join(root, "allowed.yaml")}

	args := os.Args[2:]
	switch os.Args[1] {
	case "run":
		err = run(root, data, people)
	case "allow":
		if len(args) < 2 {
			log.Fatal(usage)
		}
		var note string
		note, err = people.Allow(args[0], strings.Join(args[1:], " "))
		fmt.Println(note)
	case "remove":
		if len(args) != 1 {
			log.Fatal(usage)
		}
		err = people.Remove(args[0])
	case "where":
		err = where(data, os.Stdout)
	case "places":
		err = listPlaces(data, args, os.Stdout)
	case "swap": // see update.go
		err = swap(exe, data)
	case "list":
		var text string
		text, err = people.List()
		fmt.Println(text)
	default:
		log.Fatal(usage)
	}
	if err != nil {
		log.Fatal(err)
	}
}
