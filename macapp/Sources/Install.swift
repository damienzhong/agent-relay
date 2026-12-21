import AppKit
import Foundation

/// Opened from outside 「应用程序」 (a new version double-clicked in the
/// unpacked folder) on a Mac that has AgentRelay already, the app asks as
/// install.sh does: 升级，保留配置 (default), 全新安装 (the configuration
/// moves aside, not deleted) or 取消, then puts itself where the earlier
/// copy was and starts from there. The bundled agentrelay says what is
/// installed and what the configuration has (install-survey) and moves it
/// aside (install-reset), so the app and the scripts say and do the same.
///
/// Test hooks, as in the scripts: AGENTRELAY_SYSTEM_APPS replaces
/// /Applications; AGENTRELAY_INSTALL_CHOICE (keep, fresh, cancel) answers
/// without the alert; AGENTRELAY_INSTALL_DRY=1 leaves launchd, the other
/// processes and the relaunch alone and only moves files, then prints
/// what it did and exits.
enum Install {
    enum Choice: String {
        case keep, fresh, cancel
    }

    struct Survey {
        var apps: [(path: String, version: String)] = []
        var dataExists = false
        var dataDir = ""
        var text = ""
        var hasApp: Bool { !apps.isEmpty }
    }

    static var env: [String: String] { ProcessInfo.processInfo.environment }
    static var dry: Bool { env["AGENTRELAY_INSTALL_DRY"] == "1" }

    /// The home folder: $HOME, which the bundled agentrelay goes by too.
    static var home: String { env["HOME"].flatMap { $0.isEmpty ? nil : $0 } ?? NSHomeDirectory() }

    static func survey(app: AppDelegate, excluding: [String]) -> Survey? {
        var args = ["install-survey", "--json"]
        for e in excluding { args += ["--exclude", e] }
        let out = app.runAgentrelay(args)
        guard out.status == 0, let data = out.text.data(using: .utf8),
              let obj = try? JSONSerialization.jsonObject(with: data) as? [String: Any] else { return nil }
        var s = Survey()
        for a in obj["apps"] as? [[String: Any]] ?? [] {
            if let p = a["path"] as? String { s.apps.append((p, a["version"] as? String ?? "")) }
        }
        let d = obj["data"] as? [String: Any] ?? [:]
        s.dataExists = d["exists"] as? Bool ?? false
        s.dataDir = d["dir"] as? String ?? ""
        s.text = (obj["text"] as? String ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        return s
    }

    /// Runs the install when this copy is outside 「应用程序」 and an
    /// earlier AgentRelay (an app or a configuration) is there. False: not
    /// the case, go on as usual (the setup page offers 放到「应用程序」).
    static func offer(_ app: AppDelegate) -> Bool {
        let bundle = Bundle.main.bundleURL
        let (translocated, original) = Location.translocation(of: bundle)
        // Dry runs never go on to the setup page (it loads the real
        // LaunchAgent).
        let notMine = { () -> Bool in
            if dry { say("不用安装：照常打开引导页。"); quit(); return true }
            return false
        }
        if !translocated && Location.isRecommended(bundle) { return notMine() }
        guard let source = translocated ? original : bundle,
              let s = survey(app: app, excluding: [source.path, bundle.path]),
              s.hasApp || s.dataExists else { return notMine() }
        let choice = env["AGENTRELAY_INSTALL_CHOICE"].flatMap(Choice.init(rawValue:)) ?? ask(s)
        if choice == .cancel {
            say("取消：什么都没动。")
            quit()
            return true
        }
        do {
            let target = try run(app, choice: choice, survey: s, source: source)
            say("装好了：\(target.path)")
            if dry { quit(); return true }
            Location.relaunch(target)
        } catch {
            say("没装好：\(error)")
            if !dry {
                DispatchQueue.main.sync {
                    NSApp.activate(ignoringOtherApps: true)
                    let a = NSAlert()
                    a.messageText = "AgentRelay 没装好"
                    a.informativeText = "\(error)"
                    a.addButton(withTitle: "好")
                    a.runModal()
                }
            }
            quit()
        }
        return true
    }

    static func say(_ s: String) {
        if dry { print(s); fflush(stdout) }
    }

    static func quit() {
        DispatchQueue.main.async { NSApp.terminate(nil) }
    }

    /// The alert: what is there, the choices, which one is the default.
    static func makeAlert(_ s: Survey) -> NSAlert {
        let a = NSAlert()
        let short = { (p: String) in p.hasPrefix(home + "/") ? "~" + p.dropFirst(home.count) : p }
        let backup = short((s.dataDir as NSString).deletingLastPathComponent + "/AgentRelay-旧配置-日期时间")
        var s = s
        s.text = s.text.replacingOccurrences(of: home + "/", with: "~/")
        if s.hasApp {
            a.messageText = "这台 Mac 上已经装了 AgentRelay"
            a.informativeText = s.text + "\n\n" +
                "升级，保留配置：换成这个新版本，配置照用，不用重填。\n" +
                "全新安装：现在的配置挪到「\(backup)」，不删；新版从引导页重新开始。\n" +
                "正在做的任务会先停下，已经做的改动留在文件夹里。"
            a.addButton(withTitle: "升级，保留配置")
            a.addButton(withTitle: "全新安装")
        } else {
            a.messageText = "找到以前的 AgentRelay 配置"
            a.informativeText = s.text + "\n\n" +
                "接着用：新版直接用这些配置，不用重填。\n" +
                "重新开始：这些配置挪到「\(backup)」，不删；新版从引导页重新开始。"
            a.addButton(withTitle: "接着用以前的配置")
            a.addButton(withTitle: "重新开始")
        }
        a.addButton(withTitle: "取消").keyEquivalent = "\u{1b}"
        a.alertStyle = .informational
        return a
    }

    static func ask(_ s: Survey) -> Choice {
        var c = Choice.cancel
        DispatchQueue.main.sync {
            NSApp.activate(ignoringOtherApps: true)
            switch makeAlert(s).runModal() {
            case .alertFirstButtonReturn: c = .keep
            case .alertSecondButtonReturn: c = .fresh
            default: c = .cancel
            }
        }
        return c
    }

    enum InstallError: Error, CustomStringConvertible {
        case failed(String)
        var description: String {
            switch self {
            case .failed(let why): return why
            }
        }
    }

    /// Where this copy goes: where the earlier one is in 「应用程序」 (the
    /// system one first), else as Location.move would put it.
    static func target(for s: Survey) throws -> URL {
        let fm = FileManager.default
        let system = Location.systemApplications.appendingPathComponent(Location.bundleName)
        let user = URL(fileURLWithPath: home).appendingPathComponent("Applications").appendingPathComponent(Location.bundleName)
        let installed = Set(s.apps.map { URL(fileURLWithPath: $0.path).standardizedFileURL.path })
        if installed.contains(system.path) || fm.fileExists(atPath: system.path) {
            guard fm.isWritableFile(atPath: Location.systemApplications.path) else {
                throw InstallError.failed("\(system.path) 是管理员装的，你的账号换不了它。请管理员删掉它，再双击这个新的 AgentRelay。")
            }
            return system
        }
        if installed.contains(user.path) || fm.fileExists(atPath: user.path) { return user }
        return fm.isWritableFile(atPath: Location.systemApplications.path) ? system : user
    }

    static func run(_ app: AppDelegate, choice: Choice, survey s: Survey, source: URL) throws -> URL {
        let fm = FileManager.default
        let target = try target(for: s)
        // The earlier version's program: the one launchd starts, else the
        // one at the target, else the script mode's.
        var oldCLI: String?
        for p in [Agent.job()?.program ?? "", Agent.program(bundlePath: target.path),
                  (s.dataDir as NSString).appendingPathComponent("bin/agentrelay")]
        where !p.isEmpty && fm.isExecutableFile(atPath: p) && p != Agent.program() {
            oldCLI = p
            break
        }
        var stopped = false
        if !dry {
            // Its background ends its running tasks and exits; launchd then
            // lets go of the definition (the new copy loads it again).
            // The alert said running tasks stop: --now does not wait for
            // them; a version without --now (usage, exit 2) stops so anyway.
            if let cli = oldCLI, exec(cli, ["stop", "--now"]) == 2 { _ = exec(cli, ["stop"]) }
            if Agent.job() != nil { Agent.bootout() }
            stopped = true
            quitOtherCopies()
        }
        func restore() {
            if stopped && fm.fileExists(atPath: Agent.plistPath) { _ = Agent.bootstrap() }
        }
        if choice == .fresh {
            if let cli = oldCLI, s.dataExists { _ = exec(cli, ["cleanup"]) }
            if !dry { _ = exec("/usr/bin/pkill", ["-f", "user-data-dir=\(s.dataDir)/wt-chrome"]) }
            let r = app.runAgentrelay(["install-reset"])
            guard r.status == 0 else {
                restore()
                throw InstallError.failed("以前的配置没能挪开，什么都没换。再双击一次试试；还不行，在终端里运行安装包里的 bash install.sh --fresh。\n\n详细说明：\(r.text)")
            }
            say("以前的配置挪到了 \(r.text)")
        }
        // The earlier copy steps aside until this one is in its place.
        var aside: URL?
        if fm.fileExists(atPath: target.path) && target.standardizedFileURL.path != source.standardizedFileURL.path {
            let a = target.deletingLastPathComponent().appendingPathComponent(".AgentRelay-old-\(getpid()).app")
            do {
                try fm.moveItem(at: target, to: a)
                aside = a
            } catch {
                restore()
                throw InstallError.failed("没能换掉 \(target.path)，旧的还在原处。退出所有 AgentRelay 后再双击一次；还不行，在终端里运行安装包里的 bash install.sh。\n\n详细说明：\(error.localizedDescription)")
            }
        }
        do {
            try fm.createDirectory(at: target.deletingLastPathComponent(), withIntermediateDirectories: true)
            try fm.moveItem(at: source, to: target)
        } catch {
            if let a = aside { try? fm.moveItem(at: a, to: target) }
            restore()
            throw InstallError.failed("没能把新的 AgentRelay 放进 \(target.deletingLastPathComponent().path)，旧的已经放回原处。在终端里运行安装包里的 bash install.sh 安装。\n\n详细说明：\(error.localizedDescription)")
        }
        if let a = aside {
            if (try? fm.trashItem(at: a, resultingItemURL: nil)) == nil { try? fm.removeItem(at: a) }
        }
        if !dry { _ = try? Agent.write(bundlePath: target.path) }
        return target
    }

    /// Quits the other AgentRelayApp processes (the earlier copy's), at
    /// most 5 seconds each before a force quit.
    static func quitOtherCopies() {
        let me = ProcessInfo.processInfo.processIdentifier
        for r in NSRunningApplication.runningApplications(withBundleIdentifier: Agent.bundleID) where r.processIdentifier != me {
            r.terminate()
            let deadline = Date().addingTimeInterval(5)
            while !r.isTerminated && Date() < deadline { Thread.sleep(forTimeInterval: 0.2) }
            if !r.isTerminated { r.forceTerminate() }
        }
    }

    static func exec(_ path: String, _ args: [String]) -> Int32 {
        let p = Process()
        p.executableURL = URL(fileURLWithPath: path)
        p.arguments = args
        p.standardOutput = FileHandle.nullDevice
        p.standardError = FileHandle.nullDevice
        guard (try? p.run()) != nil else { return -1 }
        p.waitUntilExit()
        return p.terminationStatus
    }

    /// --render-install-alert <png> [keep-app|data-only]: draws the alert
    /// for a sample survey into a PNG without showing it (to check its
    /// text and layout).
    static func render(to path: String, dataOnly: Bool) {
        var s = Survey()
        s.dataDir = home + "/Library/Application Support/AgentRelay"
        s.dataExists = true
        var lines: [String] = []
        if !dataOnly {
            s.apps = [("/Applications/AgentRelay.app", "54316e3")]
            lines.append("已装的 AgentRelay：/Applications/AgentRelay.app（版本 54316e3）")
            lines.append("后台正在运行（版本 54316e3）")
        }
        lines += ["现在的配置（\(s.dataDir)）：", "  聊天工具：Lark（应用 cli_a1b2c3d4e5f6）", "  AI 助手：Kiro",
                  "  工作区：3 个（huiying、agent-relay、notes）", "  工作站点：5 个站点、2 个账号", "  任务：做过 42 件，最近一次 2026-12-15 14:30"]
        s.text = lines.joined(separator: "\n")
        let a = makeAlert(s)
        a.layout()
        guard let view = a.window.contentView, let rep = view.bitmapImageRepForCachingDisplay(in: view.bounds) else { exit(1) }
        view.cacheDisplay(in: view.bounds, to: rep)
        guard let png = rep.representation(using: .png, properties: [:]) else { exit(1) }
        try? png.write(to: URL(fileURLWithPath: path))
        exit(0)
    }
}
