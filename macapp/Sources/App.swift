import AppKit
import Foundation
import ServiceManagement
import UserNotifications

/// The LaunchAgent in Contents/Library/LaunchAgents (internal/launchd).
let agentPlist = "com.agentrelay.agent.plist"
let agentLabel = "com.agentrelay.agent"

enum Outcome {
    case success([String: Any])
    case failure(code: String, message: String)
}

/// The GUI process (LSUIElement, no windows). Opened from Finder it makes
/// sure the background runs (registering the login item the first time),
/// asks control.sock for a one-time ticket and opens the setup page in the
/// default browser. Then it stays and takes the requests that need a GUI
/// session (gui-next, gui-result). Started by the background with
/// --gui-requests, it only takes requests.
final class AppDelegate: NSObject, NSApplicationDelegate, UNUserNotificationCenterDelegate {
    let client = ControlClient(path: (dataDirectory() as NSString).appendingPathComponent("control.sock"))
    let requestsOnly = CommandLine.arguments.contains("--gui-requests")
    let flows = DispatchQueue(label: "agentrelay.flows")
    let polls = DispatchQueue(label: "agentrelay.polls")
    private let lock = NSLock()
    private var lastRequest = Date()

    /// Quit after this long without a GUI request; the background starts
    /// the app again (open -a) when it needs it.
    let idleQuit: TimeInterval = 3600
    /// Quit when the background has been unreachable this long.
    let goneQuit: TimeInterval = 120

    func applicationDidFinishLaunching(_ notification: Notification) {
        UNUserNotificationCenter.current().delegate = self
        if !requestsOnly {
            flows.async { self.openSetupPage() }
        }
        polls.async { self.pollLoop() }
    }

    /// Double-clicking the app while it runs opens the setup page again.
    func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows flag: Bool) -> Bool {
        flows.async { self.openSetupPage() }
        return false
    }

    // MARK: setup page

    func openSetupPage() {
        do {
            try ensureBackground()
            let reply = try client.call(["op": "ticket"], timeout: 15)
            guard let s = reply["url"] as? String, let url = URL(string: s) else {
                throw ControlError.io("no setup page address")
            }
            DispatchQueue.main.async { NSWorkspace.shared.open(url) }
        } catch AppError.loginItemOff {
            alert("AgentRelay 的后台被关掉了",
                  "在「系统设置 → 通用 → 登录项」里打开 AgentRelay，后台才能运行。打开之后再双击 AgentRelay。",
                  loginItems: true)
        } catch {
            alert("AgentRelay 的后台没有启动", "\(error)", loginItems: true)
        }
    }

    enum AppError: Error, CustomStringConvertible {
        case loginItemOff
        case notReady
        var description: String {
            switch self {
            case .loginItemOff: return "登录项被关掉了"
            case .notReady: return "后台没有在 30 秒内就绪"
            }
        }
    }

    /// Makes sure the background answers: registers the LaunchAgent with
    /// SMAppService the first time, kickstarts it when it is registered but
    /// stopped, and waits until ping says running.
    func ensureBackground() throws {
        if (try? state()) == "running" { return }
        if (try? state()) == nil {
            let service = SMAppService.agent(plistName: agentPlist)
            switch service.status {
            case .enabled:
                kickstart()
            case .requiresApproval:
                SMAppService.openSystemSettingsLoginItems()
                throw AppError.loginItemOff
            default:
                try service.register()
                if service.status == .requiresApproval {
                    SMAppService.openSystemSettingsLoginItems()
                    throw AppError.loginItemOff
                }
            }
        }
        let deadline = Date().addingTimeInterval(30)
        while Date() < deadline {
            if (try? state()) == "running" { return }
            Thread.sleep(forTimeInterval: 0.25)
        }
        throw AppError.notReady
    }

    func state() throws -> String? {
        try client.call(["op": "ping"], timeout: 5)["state"] as? String
    }

    func kickstart() {
        let p = Process()
        p.executableURL = URL(fileURLWithPath: "/bin/launchctl")
        p.arguments = ["kickstart", "gui/\(getuid())/\(agentLabel)"]
        try? p.run()
        p.waitUntilExit()
    }

    func alert(_ title: String, _ text: String, loginItems: Bool) {
        DispatchQueue.main.async {
            NSApp.activate(ignoringOtherApps: true)
            let a = NSAlert()
            a.messageText = title
            a.informativeText = text
            if loginItems {
                a.addButton(withTitle: "打开「登录项」设置")
            }
            a.addButton(withTitle: "好")
            if a.runModal() == .alertFirstButtonReturn && loginItems {
                SMAppService.openSystemSettingsLoginItems()
            }
        }
    }

    // MARK: GUI requests

    func pollLoop() {
        var goneSince: Date?
        while true {
            do {
                let reply = try client.call(["op": "gui-next", "wait_ms": 25000], timeout: 40)
                goneSince = nil
                if let req = reply["request"] as? [String: Any] {
                    touch()
                    DispatchQueue.global().async { self.handle(req) }
                }
            } catch {
                if goneSince == nil { goneSince = Date() }
                if Date().timeIntervalSince(goneSince!) > goneQuit { quit() }
                Thread.sleep(forTimeInterval: 1)
            }
            if idle() > idleQuit { quit() }
        }
    }

    func touch() {
        lock.lock()
        lastRequest = Date()
        lock.unlock()
    }

    func idle() -> TimeInterval {
        lock.lock()
        defer { lock.unlock() }
        return Date().timeIntervalSince(lastRequest)
    }

    func quit() {
        DispatchQueue.main.async { NSApp.terminate(nil) }
        Thread.sleep(forTimeInterval: 5)
    }

    func handle(_ req: [String: Any]) {
        guard let id = req["id"] as? String, let kind = req["kind"] as? String else { return }
        let params = req["params"] as? [String: Any] ?? [:]
        var after: (() -> Void)?
        let outcome: Outcome
        switch kind {
        case "pick_folder":
            outcome = pickFolder(params)
        case "app_location":
            outcome = .success(Location.describe())
        case "move_app":
            (outcome, after) = moveApp()
        case "notification_permission":
            outcome = requestNotifications()
        case "notify":
            outcome = notify(params)
        case "login_item":
            outcome = loginItem(params)
        default:
            outcome = .failure(code: "unsupported", message: kind)
        }
        var answer: [String: Any] = ["op": "gui-result", "id": id]
        switch outcome {
        case .success(let result):
            answer["result"] = result
        case .failure(let code, let message):
            answer["error"] = code
            answer["message"] = message
        }
        _ = try? client.call(answer, timeout: 10)
        after?()
    }

    func pickFolder(_ p: [String: Any]) -> Outcome {
        DispatchQueue.main.sync {
            NSApp.activate(ignoringOtherApps: true)
            let panel = NSOpenPanel()
            panel.canChooseDirectories = true
            panel.canChooseFiles = false
            panel.allowsMultipleSelection = false
            panel.canCreateDirectories = true
            panel.prompt = "选择"
            if let m = p["prompt"] as? String, !m.isEmpty { panel.message = m }
            if let d = p["directory"] as? String, !d.isEmpty {
                panel.directoryURL = URL(fileURLWithPath: d, isDirectory: true)
            }
            guard panel.runModal() == .OK, let url = panel.url else {
                return .failure(code: "cancelled", message: "")
            }
            guard let path = realPath(url.path) else {
                return .failure(code: "failed", message: "读不到所选文件夹的真实路径")
            }
            return .success(["path": path])
        }
    }

    /// Moving unregisters the login item first, while the bundle is still
    /// where SMAppService registered it, which stops the background; the
    /// moved copy registers it again from the new location and reopens the
    /// setup page. So an answer after the move usually finds no background.
    /// An AgentRelay.app already at /Applications is answered while the
    /// background still runs; a move that fails registers the login item
    /// again where the app is, tells the user and reopens the setup page.
    func moveApp() -> (Outcome, (() -> Void)?) {
        let bundle = Bundle.main.bundleURL
        let (translocated, _) = Location.translocation(of: bundle)
        if !translocated && Location.isRecommended(bundle) {
            return (.success(["path": bundle.path]), nil)
        }
        let system = Location.systemApplications.appendingPathComponent(Location.bundleName)
        if FileManager.default.fileExists(atPath: system.path) {
            return (.failure(code: "target_exists", message: system.path), nil)
        }
        let service = SMAppService.agent(plistName: agentPlist)
        let wasRegistered = service.status == .enabled
        if wasRegistered { try? service.unregister() }
        do {
            let target = try Location.move()
            return (.success(["path": target.path]), { Location.relaunch(target) })
        } catch {
            if wasRegistered { try? service.register() }
            let code: String
            let message: String
            switch error {
            case Location.MoveError.targetExists(let path):
                (code, message) = ("target_exists", path)
            case Location.MoveError.failed(let why):
                (code, message) = ("failed", why)
            default:
                (code, message) = ("failed", "\(error)")
            }
            alert("没能移动 AgentRelay", message.isEmpty ? code : message, loginItems: false)
            flows.async { self.openSetupPage() }
            return (.failure(code: code, message: message), nil)
        }
    }

    func requestNotifications() -> Outcome {
        let sem = DispatchSemaphore(value: 0)
        var granted = false
        UNUserNotificationCenter.current().requestAuthorization(options: [.alert, .sound]) { ok, _ in
            granted = ok
            sem.signal()
        }
        sem.wait()
        return .success(["granted": granted])
    }

    func notify(_ p: [String: Any]) -> Outcome {
        let content = UNMutableNotificationContent()
        content.title = p["title"] as? String ?? "AgentRelay"
        content.body = p["body"] as? String ?? ""
        let request = UNNotificationRequest(identifier: UUID().uuidString, content: content, trigger: nil)
        let sem = DispatchSemaphore(value: 0)
        var delivered = false
        let center = UNUserNotificationCenter.current()
        center.getNotificationSettings { settings in
            guard settings.authorizationStatus == .authorized || settings.authorizationStatus == .provisional else {
                sem.signal()
                return
            }
            center.add(request) { err in
                delivered = err == nil
                sem.signal()
            }
        }
        sem.wait()
        return .success(["delivered": delivered])
    }

    func loginItem(_ p: [String: Any]) -> Outcome {
        let service = SMAppService.agent(plistName: agentPlist)
        do {
            switch p["action"] as? String ?? "status" {
            case "status": break
            case "register": try service.register()
            case "unregister": try service.unregister()
            case let other: return .failure(code: "unsupported", message: other)
            }
        } catch {
            return .failure(code: "failed", message: error.localizedDescription)
        }
        return .success(["status": statusName(service.status)])
    }

    func statusName(_ s: SMAppService.Status) -> String {
        switch s {
        case .enabled: return "enabled"
        case .requiresApproval: return "requires_approval"
        case .notRegistered: return "not_registered"
        case .notFound: return "not_found"
        @unknown default: return "unknown"
        }
    }

    // MARK: notifications

    /// Clicking a notification opens the setup page, which shows the
    /// earliest step not yet done: the one the notification was about.
    func userNotificationCenter(_ center: UNUserNotificationCenter, didReceive response: UNNotificationResponse,
                                withCompletionHandler completionHandler: @escaping () -> Void) {
        flows.async { self.openSetupPage() }
        completionHandler()
    }

    func userNotificationCenter(_ center: UNUserNotificationCenter, willPresent notification: UNNotification,
                                withCompletionHandler completionHandler: @escaping (UNNotificationPresentationOptions) -> Void) {
        completionHandler([.banner, .sound])
    }
}
