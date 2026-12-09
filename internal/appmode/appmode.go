// Package appmode says how the owner reaches AgentRelay again. In the app
// (AgentRelay.app) that is a double click; in the script mode
// (scripts/install-cli.sh, no app) it is the installed program's commands.
// Text that tells the owner what to do is built here, so it names the way
// that exists on this Mac.
package appmode

import (
	"os"
	"path/filepath"
	"strings"
)

// exe is the running program: inside the app's Contents/MacOS, or not.
var exe, inBundle = locate()

func locate() (string, bool) {
	p, err := os.Executable()
	if err != nil {
		return "", false
	}
	return p, bundled(p)
}

// bundled is the rule of internal/app.AppBundle: the program lies in an
// AgentRelay bundle's Contents/MacOS.
func bundled(p string) bool {
	macOS := filepath.Dir(p)
	contents := filepath.Dir(macOS)
	bundle := filepath.Dir(contents)
	return filepath.Base(macOS) == "MacOS" && filepath.Base(contents) == "Contents" && strings.HasSuffix(bundle, ".app")
}

// Use sets the program the wording is for, instead of the running one (tests
// pick the app's wording with it, so golden text does not depend on a path).
func Use(p string) { exe, inBundle = p, bundled(p) }

// InBundle is true when the program runs from AgentRelay.app.
func InBundle() bool { return inBundle }

// Cmd is an agentrelay command for the owner to type: the bare name in the
// app, the installed program's path in the script mode.
func Cmd(sub string) string {
	if inBundle || exe == "" {
		return "agentrelay " + sub
	}
	return shellQuote(exe) + " " + sub
}

// Open is the owner's way to open AgentRelay again, as a verb phrase.
func Open() string {
	if inBundle {
		return "双击 AgentRelay.app"
	}
	return "运行 " + Cmd("setup")
}

// Install is how the owner installs or updates AgentRelay, as a verb phrase.
func Install() string {
	if inBundle {
		return "双击 AgentRelay.app"
	}
	return "在解压出来的文件夹里运行 bash install-cli.sh"
}

// Start is how the owner starts the background.
func Start() string {
	if inBundle {
		return "运行 agentrelay start，或双击 AgentRelay.app"
	}
	return "运行 " + Cmd("start")
}

// Setup is how the owner opens the setup page.
func Setup() string {
	if inBundle {
		return "双击 AgentRelay.app，或运行 agentrelay setup"
	}
	return "运行 " + Cmd("setup")
}

// shellQuote quotes a path for the owner's shell (the installed path has a
// space in it: Application Support).
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
