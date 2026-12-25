import AppKit
import Foundation
import ServiceManagement
import UserNotifications

enum Outcome {
    case success([String: Any])
    case failure(code: String, message: String)
}

/// The GUI process (LSUIElement). Opened from Finder it makes sure the
/// background runs (loading the LaunchAgent, Agent.swift), asks
/// control.sock for a one-time ticket and opens the console in its own
/// window (Window.swift; 「在浏览器里打开」 in the menu opens the same page in
/// the default browser). While the window is open the app has a Dock icon
/// and a menu bar. It stays and takes the requests that need a GUI session
/// (gui-next, gui-result). Started by the background with --gui-requests,
/// it only takes requests.
final class AppDelegate: NSObject, NSApplicationDelegate, UNUserNotificationCenterDelegate {
    let client = ControlClient(path: (dataDirectory() as NSString).appendingPathComponent("control.sock"))
    let requestsOnly = CommandLine.arguments.contains("--gui-requests")
    let flows = DispatchQueue(label: "agentrelay.flows")
    let polls = DispatchQueue(label: "agentrelay.polls")
    private let lock = NSLock()
    private var lastRequest = Date()
    /// When the setup page was last opened, and how long after that a
    /// reopen event is taken as the same open.
    private var lastOpened: Date?
    let reopenQuiet: TimeInterval = 15
    /// The console window, and whether it is open (read by pollLoop).
    lazy var console = ConsoleWindow(ticket: { try self.pageURL() }, changed: { open in self.windowChanged(open) })
    private var windowOpen = false

    /// Quit after this long without a GUI request; the background starts
    /// the app again (open -a) when it needs it.
    let idleQuit: TimeInterval = 3600
    /// Quit when the background has been unreachable this long.
    let goneQuit: TimeInterval = 120
    /// The app's own file as it was when this process started. macOS shows
    /// the open panel through a service that checks the code signature of
    /// the file the process came from; once an update or a rebuild replaces
    /// that file, panels no longer appear and fail as if cancelled.
    let startImage = AppDelegate.imageID()
    static func imageID() -> String? {
        guard let url = Bundle.main.executableURL,
              let a = try? FileManager.default.attributesOfItem(atPath: url.path) else { return nil }
        return "\(a[.systemFileNumber] ?? 0)-\(a[.modificationDate] ?? "")"
    }
    /// Whether the file this process started from has been replaced or removed.
    var replaced: Bool {
        guard let start = startImage else { return false }
        return AppDelegate.imageID() != start
    }

    func applicationDidFinishLaunching(_ notification: Notification) {
        UNUserNotificationCenter.current().delegate = self
        NSApp.mainMenu = mainMenu()
        if !requestsOnly {
            flows.async {
                // A new version opened outside 「应用程序」 on a Mac with an
                // earlier one: ask first, then install (Install.swift).
                if Install.offer(self) { return }
                self.openSetupPage()
            }
        }
        polls.async { self.pollLoop() }
    }

    /// Double-clicking the app while it runs opens the setup page again;
    /// a reopen right after the page was opened (a second click while the
    /// app starts, or the background's open -a) does not open another tab.
    func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows flag: Bool) -> Bool {
        if console.isOpen {
            console.show(URL(string: "about:blank")!)
            return false
        }
        lock.lock()
        let recent = lastOpened.map { Date().timeIntervalSince($0) < reopenQuiet } ?? false
        lock.unlock()
        if !recent {
            flows.async { self.openSetupPage() }
        }
        return false
    }

    // MARK: setup page

    func openSetupPage() {
        lock.lock()
        lastOpened = Date()
        lock.unlock()
        do {
            if DispatchQueue.main.sync(execute: { self.console.isOpen }) {
                DispatchQueue.main.async { self.console.show(URL(string: "about:blank")!) }
                return
            }
            try ensureBackground()
            let url = try pageURL()
            DispatchQueue.main.async { self.console.show(url) }
        } catch AppError.loginItemOff {
            alert("AgentRelay 的后台被关掉了",
                  "在「系统设置 → 通用 → 登录项」里打开 AgentRelay，后台才能运行。打开之后再双击 AgentRelay。",
                  loginItems: true)
        } catch {
            alert("AgentRelay 的后台没有启动", "\(error)", loginItems: true)
        }
    }

    /// pageURL is the console's address with a new one-time ticket.
    func pageURL() throws -> URL {
        let reply = try client.call(["op": "ticket"], timeout: 15)
        guard let s = reply["url"] as? String, let url = URL(string: s) else {
            throw ControlError.io("no setup page address")
        }
        return url
    }

    /// windowChanged: with the console window open the app shows in the
    /// Dock and the menu bar and does not quit when idle.
    func windowChanged(_ open: Bool) {
        lock.lock()
        windowOpen = open
        lock.unlock()
        touch()
        NSApp.setActivationPolicy(open ? .regular : .accessory)
        if open { NSApp.activate(ignoringOtherApps: true) }
    }

    func mainMenu() -> NSMenu {
        let menu = NSMenu()
        func sub(_ title: String, _ items: [NSMenuItem]) {
            let top = NSMenuItem(title: title, action: nil, keyEquivalent: "")
            let m = NSMenu(title: title)
            items.forEach { m.addItem($0) }
            top.submenu = m
            menu.addItem(top)
        }
        func item(_ t: String, _ a: Selector?, _ k: String, _ target: AnyObject? = nil) -> NSMenuItem {
            let i = NSMenuItem(title: t, action: a, keyEquivalent: k)
            i.target = target
            return i
        }
        sub("AgentRelay", [item("在浏览器里打开", #selector(openInBrowser), "b", self), .separator(),
                           item("隐藏 AgentRelay", #selector(NSApplication.hide(_:)), "h"),
                           item("退出 AgentRelay 窗口", #selector(NSApplication.terminate(_:)), "q")])
        sub("编辑", [item("撤销", Selector(("undo:")), "z"), item("重做", Selector(("redo:")), "Z"), .separator(),
                   item("剪切", #selector(NSText.cut(_:)), "x"), item("拷贝", #selector(NSText.copy(_:)), "c"),
                   item("粘贴", #selector(NSText.paste(_:)), "v"), item("全选", #selector(NSText.selectAll(_:)), "a")])
        sub("显示", [item("重新载入", #selector(reloadPage), "r", self)])
        sub("窗口", [item("最小化", #selector(NSWindow.performMiniaturize(_:)), "m"),
                   item("关闭", #selector(NSWindow.performClose(_:)), "w")])
        return menu
    }

    @objc func openInBrowser() { console.openInBrowser() }
    @objc func reloadPage() { console.reload() }

    enum AppError: Error, CustomStringConvertible {
        case loginItemOff
        case notLoaded(String)
        case notReady
        var description: String {
            switch self {
            case .loginItemOff: return "登录项被关掉了"
            case .notLoaded(let why): return "launchd 没有加载后台：\(why)"
            case .notReady: return "后台没有在 30 秒内就绪"
            }
        }
    }

    /// Makes sure the background answers, started by launchd from this
    /// app: undoes an old SMAppService registration, writes the
    /// LaunchAgent definition for this location, unloads a service loaded
    /// from another definition or program, loads it when it is not loaded
    /// and starts it when it is stopped; restarts it (kickstart -k) when it
    /// still does not answer.
    func ensureBackground() throws {
        Agent.migrate()
        let changed = try Agent.write()
        var job = Agent.job()
        // A background launchd did not start (agentrelay serve in a
        // terminal) keeps the data directory; leave launchd alone.
        if job == nil, (try? state()) == "running" { return }
        if let j = job, changed || !j.isOurs {
            Agent.bootout()
            job = nil
        }
        if job == nil {
            let (status, output) = Agent.bootstrap()
            if status != 0 {
                if Agent.disabled() {
                    SMAppService.openSystemSettingsLoginItems()
                    throw AppError.loginItemOff
                }
                throw AppError.notLoaded(output.trimmingCharacters(in: .whitespacesAndNewlines))
            }
        } else if !job!.running {
            Agent.kickstart(kill: false)
        } else if let running = try? client.call(["op": "ping"], timeout: 5)["version"] as? String,
                  let mine = bundledVersion(), running != mine {
            // The app was replaced while the old background kept running
            // (dragged over in Finder): stop it the normal way, so running
            // tasks end cleanly, and start the program now in the bundle.
            stopBackground()
            Agent.kickstart(kill: false)
        }
        if waitRunning(30) { return }
        Agent.kickstart(kill: true)
        if waitRunning(30) { return }
        throw AppError.notReady
    }

    func waitRunning(_ seconds: TimeInterval) -> Bool {
        let deadline = Date().addingTimeInterval(seconds)
        while Date() < deadline {
            if (try? state()) == "running" { return true }
            Thread.sleep(forTimeInterval: 0.25)
        }
        return false
    }

    /// The version of the agentrelay program in this bundle, as
    /// `agentrelay version` prints it; nil when it cannot be run.
    func bundledVersion() -> String? {
        let out = runAgentrelay(["version"])
        guard out.status == 0 else { return nil }
        let words = out.text.split(separator: " ")
        return words.count == 2 && words[0] == "agentrelay" ? String(words[1]) : nil
    }

    /// `agentrelay stop --now`: the background stops taking work, ends
    /// running tasks at once (the app was replaced; nobody is there to wait
    /// for them) and exits 0, which KeepAlive does not restart.
    func stopBackground() {
        _ = runAgentrelay(["stop", "--now"])
    }

    func runAgentrelay(_ args: [String]) -> (status: Int32, text: String) {
        let p = Process()
        p.executableURL = URL(fileURLWithPath: Bundle.main.bundlePath + "/Contents/MacOS/agentrelay")
        p.arguments = args
        let pipe = Pipe()
        p.standardOutput = pipe
        p.standardError = FileHandle.nullDevice
        guard (try? p.run()) != nil else { return (-1, "") }
        let data = pipe.fileHandleForReading.readDataToEndOfFile()
        p.waitUntilExit()
        let text = String(decoding: data, as: UTF8.self).trimmingCharacters(in: .whitespacesAndNewlines)
        return (p.terminationStatus, text)
    }

    func state() throws -> String? {
        try client.call(["op": "ping"], timeout: 5)["state"] as? String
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
            lock.lock()
            let open = windowOpen
            lock.unlock()
            if idle() > idleQuit && !open { quit() }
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
        if replaced {
            // Say so, then quit: the background starts a new process and asks again.
            _ = try? client.call(["op": "gui-result", "id": id, "error": "gui_stale",
                                  "message": "AgentRelayApp 的程序文件已被替换"], timeout: 10)
            quit()
            return
        }
        var after: (() -> Void)?
        let outcome: Outcome
        switch kind {
        case "pick_folder":
            outcome = pickFolder(params)
        case "screenshot":
            outcome = screenshot(params)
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
        case "confirm":
            outcome = confirm(params)
        case "dismiss":
            outcome = dismiss(params)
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

    /// 截屏: the console window steps aside, the owner drags a box
    /// (screencapture -i, esc cancels), the window comes back. The picture
    /// goes to the path the background gave, in its data directory.
    func screenshot(_ p: [String: Any]) -> Outcome {
        guard let path = p["path"] as? String, path.hasPrefix("/") else {
            return .failure(code: "failed", message: "没有给截图存放的位置")
        }
        try? FileManager.default.removeItem(atPath: path)
        let hidden = DispatchQueue.main.sync { console.stepAside() }
        defer { DispatchQueue.main.sync { if hidden { console.stepBack() } } }
        Thread.sleep(forTimeInterval: hidden ? 0.35 : 0.05)
        let t = Process()
        t.executableURL = URL(fileURLWithPath: "/usr/sbin/screencapture")
        t.arguments = ["-i", "-x", "-t", "png", path]
        do {
            try t.run()
        } catch {
            return .failure(code: "failed", message: "截图程序没能启动：\(error.localizedDescription)")
        }
        t.waitUntilExit()
        guard FileManager.default.fileExists(atPath: path) else {
            return .failure(code: "cancelled", message: "")
        }
        return .success(["path": path])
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

    /// Moving unloads the LaunchAgent first, which stops the background,
    /// and after the move rewrites its definition for the new location;
    /// the moved copy loads it and reopens the setup page. So an answer
    /// after the move usually finds no background. An AgentRelay.app
    /// already at /Applications is answered while the background still
    /// runs; a move that fails loads the LaunchAgent again where the app
    /// is, tells the user and reopens the setup page.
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
        let wasLoaded = Agent.job() != nil
        if wasLoaded { Agent.bootout() }
        do {
            let target = try Location.move()
            _ = try? Agent.write(bundlePath: target.path)
            return (.success(["path": target.path]), { Location.relaunch(target) })
        } catch {
            if wasLoaded { _ = Agent.bootstrap() }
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

    /// A modal alert asking to allow one action (a work site write). The
    /// first button, 不允许, is the default (Return); no click within
    /// timeout_sec closes it as not allowed. Production gets a red stop sign.
    /// The key of the confirm alert on screen (dismiss closes it) and
    /// whether it was closed that way. Main thread only.
    var shownConfirm: String?
    var dismissedConfirm = false

    /// Closes the confirm alert with this key: the owner answered on the
    /// phone or in the console.
    func dismiss(_ p: [String: Any]) -> Outcome {
        let key = p["key"] as? String ?? ""
        DispatchQueue.main.async {
            if !key.isEmpty && self.shownConfirm == key {
                self.dismissedConfirm = true
                NSApp.abortModal()
            }
        }
        return .success([:])
    }

    func confirm(_ p: [String: Any]) -> Outcome {
        let timeout = max(5, (p["timeout_sec"] as? Double) ?? 120)
        let key = p["key"] as? String
        var approved = false
        var timedOut = false
        var dismissed = false
        DispatchQueue.main.sync {
            self.shownConfirm = key
            self.dismissedConfirm = false
            defer { self.shownConfirm = nil }
            NSApp.activate(ignoringOtherApps: true)
            let a = NSAlert()
            a.messageText = p["title"] as? String ?? "AgentRelay"
            a.informativeText = p["message"] as? String ?? ""
            if p["critical"] as? Bool ?? false {
                a.alertStyle = .critical
                let red = NSImage.SymbolConfiguration(pointSize: 48, weight: .bold)
                    .applying(NSImage.SymbolConfiguration(paletteColors: [.white, .systemRed]))
                if let stop = NSImage(systemSymbolName: "exclamationmark.octagon.fill", accessibilityDescription: "生产")?
                    .withSymbolConfiguration(red) {
                    a.icon = stop
                }
            } else {
                a.alertStyle = .warning
            }
            a.addButton(withTitle: "不允许").keyEquivalent = "\r"
            a.addButton(withTitle: "允许").keyEquivalent = ""
            a.window.level = .floating
            let timer = Timer(timeInterval: timeout, repeats: false) { _ in
                timedOut = true
                NSApp.abortModal()
            }
            RunLoop.main.add(timer, forMode: .modalPanel)
            let r = a.runModal()
            timer.invalidate()
            dismissed = self.dismissedConfirm
            approved = r == .alertSecondButtonReturn && !timedOut && !dismissed
        }
        return .success(["approved": approved, "timed_out": timedOut, "dismissed": dismissed])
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
        switch p["action"] as? String ?? "status" {
        case "status":
            break
        case "register":
            do {
                try Agent.register()
            } catch {
                return .failure(code: "failed", message: "\(error)")
            }
        case "unregister":
            if !Agent.unregister() {
                return .failure(code: "failed", message: "没能卸下 \(Agent.label)")
            }
        case let other:
            return .failure(code: "unsupported", message: other)
        }
        return .success(["status": Agent.status()])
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
