package card

import "agentrelay/internal/appmode"

// The golden texts are the app's wording, whatever binary runs the tests.
func init() { appmode.Use("/Applications/AgentRelay.app/Contents/MacOS/agentrelay") }
