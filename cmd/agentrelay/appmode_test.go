package main

import "agentrelay/internal/appmode"

// The expectations are the app's wording, whatever binary runs the tests.
func init() { appmode.Use("/Applications/AgentRelay.app/Contents/MacOS/agentrelay") }
