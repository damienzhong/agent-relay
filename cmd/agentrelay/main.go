// Command agentrelay is the AgentRelay CLI and background process.
package main

import (
	"fmt"
	"os"
)

var version = "dev"

func main() {
	if len(os.Args) == 2 && os.Args[1] == "version" {
		fmt.Println("agentrelay", version)
		return
	}
	fmt.Fprintln(os.Stderr, "usage: agentrelay version")
	os.Exit(2)
}
