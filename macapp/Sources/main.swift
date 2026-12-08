import AppKit
import ServiceManagement

// A write to control.sock after the background closed it must not kill
// the app.
signal(SIGPIPE, SIG_IGN)

// Unloads the LaunchAgent, deletes its definition and undoes an old
// SMAppService registration; exits 0 when no service and no definition is
// left.
if CommandLine.arguments.contains("--unregister-login-item") {
    let ok = Agent.unregister()
    try? SMAppService.agent(plistName: Agent.plistName).unregister()
    print(ok ? "login item unregistered" : "login item not unregistered")
    exit(ok ? 0 : 1)
}
let application = NSApplication.shared
let delegate = AppDelegate()
application.delegate = delegate
application.setActivationPolicy(.accessory)
application.run()
