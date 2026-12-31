// Dingo answers text messages by running coding agents on GitHub repos. A
// connector ties it to a messaging platform; see connector.go.
//
// Everything lives beside the binary's parent directory (<root>/bin/dingo):
// config.yaml, allowed.yaml, chats/ (settings), data/ (state), ws/ (workspace).
package main

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
)

const usage = `usage: dingo <command>
  run                     answer messages
  allow <number> <name>   approve someone
  remove <number>         remove someone's approval
  list                    show who is approved`

func main() {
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
	people := &people{path: filepath.Join(root, "allowed.yaml")}

	args := os.Args[2:]
	switch os.Args[1] {
	case "run":
		err = run(root, data, people)
	case "allow":
		if len(args) < 2 {
			log.Fatal(usage)
		}
		var note string
		note, err = people.allow(args[0], strings.Join(args[1:], " "))
		fmt.Println(note)
	case "remove":
		if len(args) != 1 {
			log.Fatal(usage)
		}
		err = people.remove(args[0])
	case "swap": // see update.go
		err = swap(exe, data)
	case "list":
		var text string
		text, err = people.list()
		fmt.Println(text)
	default:
		log.Fatal(usage)
	}
	if err != nil {
		log.Fatal(err)
	}
}
