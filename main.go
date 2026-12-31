// Dingo answers text messages by running coding agents on GitHub repos. A
// connector ties it to a messaging platform; see src/connect/connector.go.
//
// Everything lives beside the binary's parent directory (<root>/bin/dingo):
// config.yaml, allowed.yaml, chats/ (settings), data/ (state), ws/ (workspace).
package main

import dingo "github.com/amichaelyu/dingo/src"

func main() { dingo.Main() }
