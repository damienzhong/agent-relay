import AppKit
import ServiceManagement

// A write to control.sock after the background closed it must not kill
// the app.
signal(SIGPIPE, SIG_IGN)

// scripts/build-app.sh --install runs the installed copy with this flag
// before replacing it: the login item is unregistered by the copy that
// registered it, and the new copy registers it again when it opens.
// Info.plist's AgentRelayUnregisterLoginItem says a copy understands it.
if CommandLine.arguments.contains("--unregister-login-item") {
    do {
        try SMAppService.agent(plistName: agentPlist).unregister()
        print("login item unregistered")
        exit(0)
    } catch {
        print("login item not unregistered: \(error)")
        exit(1)
    }
}
let application = NSApplication.shared
let delegate = AppDelegate()
application.delegate = delegate
application.setActivationPolicy(.accessory)
application.run()
