// Command golighthouse runs Lighthouse and AI agent-readiness checks across
// every page of a website.
package main

import (
	"os"

	"golighthouse/internal/cli"
)

var version = "dev"

func main() {
	os.Exit(cli.Execute(version))
}
