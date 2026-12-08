import Foundation
import ServiceManagement

/// The background's LaunchAgent (design「macOS 分发及启动」): a plain
/// definition in ~/Library/LaunchAgents that the GUI process writes with
/// the app's absolute path and loads with launchctl. Not SMAppService:
/// once the bundle it registered was replaced, launchd could not start the
/// agent again (exit 78) until the user turned it off and on in Login
/// Items (verification/task-26-v4.md).
enum Agent {
    static let label = "com.agentrelay.agent"
    static let plistName = "com.agentrelay.agent.plist"
    static let bundleID = "com.agentrelay.AgentRelay"
    static var domain: String { "gui/\(getuid())" }
    static var target: String { "\(domain)/\(label)" }
    static var plistPath: String {
        (NSHomeDirectory() as NSString).appendingPathComponent("Library/LaunchAgents/\(plistName)")
    }

    static func program(bundlePath: String = Bundle.main.bundlePath) -> String {
        (bundlePath as NSString).appendingPathComponent("Contents/MacOS/agentrelay")
    }

    static func definition(bundlePath: String) -> [String: Any] {
        [
            "Label": label,
            "ProgramArguments": [program(bundlePath: bundlePath), "serve"],
            "RunAtLoad": true,
            // Restart after a crash, not after a clean stop (agentrelay stop).
            "KeepAlive": ["SuccessfulExit": false],
            // After the background's own stop deadline (30 s).
            "ExitTimeOut": 60,
            // Login Items shows it as AgentRelay.
            "AssociatedBundleIdentifiers": [bundleID],
        ]
    }

    enum WriteError: Error, CustomStringConvertible {
        case failed(String)
        var description: String {
            switch self {
            case .failed(let why): return "写不了 \(Agent.plistPath)：\(why)"
            }
        }
    }

    /// Writes the definition for the app at bundlePath, atomically and
    /// 0644, unless the file already says the same. True when it wrote.
    @discardableResult
    static func write(bundlePath: String = Bundle.main.bundlePath) throws -> Bool {
        let want = definition(bundlePath: bundlePath)
        if let old = FileManager.default.contents(atPath: plistPath),
           let dict = try? PropertyListSerialization.propertyList(from: old, format: nil) as? NSDictionary,
           dict.isEqual(to: want) {
            return false
        }
        let data = try PropertyListSerialization.data(fromPropertyList: want, format: .xml, options: 0)
        let dir = (plistPath as NSString).deletingLastPathComponent
        try FileManager.default.createDirectory(atPath: dir, withIntermediateDirectories: true)
        let tmp = (dir as NSString).appendingPathComponent(".\(plistName).\(getpid()).tmp")
        guard FileManager.default.createFile(atPath: tmp, contents: data),
              chmod(tmp, 0o644) == 0, rename(tmp, plistPath) == 0
        else {
            let why = errnoText()
            unlink(tmp)
            throw WriteError.failed(why)
        }
        return true
    }

    /// The loaded service as launchctl print shows it: path is the
    /// definition file ("(submitted by smd…)" for an SMAppService job),
    /// program the executable. nil when it is not loaded.
    struct Job {
        let path: String
        let program: String
        let running: Bool
        var isOurs: Bool { path == Agent.plistPath && program == Agent.program() }
    }

    static func job() -> Job? {
        let (status, out) = launchctl(["print", target])
        guard status == 0 else { return nil }
        func value(_ key: String) -> String {
            let prefix = "\t\(key) = "
            for line in out.split(separator: "\n") where line.hasPrefix(prefix) {
                return String(line.dropFirst(prefix.count))
            }
            return ""
        }
        return Job(path: value("path"), program: value("program"), running: value("state") == "running")
    }

    /// Undoes the SMAppService registration of earlier versions, once per
    /// user, and unloads a service of this label that does not come from
    /// the definition file. Once the registering bundle was replaced the
    /// unregister fails (smd: "Item real path failed") and the old
    /// background item stays in BTM; the definition file is filed under it
    /// and loads all the same. The bundle has no Contents/Library/
    /// LaunchAgents plist, so smd cannot submit the old job again.
    static func migrate() {
        let key = "MigratedFromSMAppService"
        if !UserDefaults.standard.bool(forKey: key) {
            let old = SMAppService.agent(plistName: plistName)
            if old.status != .notRegistered { try? old.unregister() }
            UserDefaults.standard.set(true, forKey: key)
        }
        if let j = job(), j.path != plistPath { bootout() }
    }

    static func bootstrap() -> (status: Int32, output: String) {
        launchctl(["bootstrap", domain, plistPath])
    }

    /// Unloads the service (launchd stops the background) and waits until
    /// launchd has dropped it, at most 70 s (ExitTimeOut plus a margin).
    static func bootout() {
        launchctl(["bootout", target])
        let deadline = Date().addingTimeInterval(70)
        while job() != nil && Date() < deadline {
            Thread.sleep(forTimeInterval: 0.25)
        }
    }

    /// kickstart starts the background unless it runs; with kill it
    /// restarts a running one.
    static func kickstart(kill: Bool) {
        launchctl(kill ? ["kickstart", "-k", target] : ["kickstart", target])
    }

    /// Turned off with launchctl disable (or in Login Items, when that
    /// lands there).
    static func disabled() -> Bool {
        let (_, out) = launchctl(["print-disabled", domain])
        return out.contains("\"\(label)\" => disabled") || out.contains("\"\(label)\" => true")
    }

    /// The login_item status: enabled (definition written and loaded),
    /// requires_approval (written, but launchd did not load it: turned
    /// off in Login Items), not_registered (no definition file).
    static func status() -> String {
        guard FileManager.default.fileExists(atPath: plistPath) else { return "not_registered" }
        return job() != nil ? "enabled" : "requires_approval"
    }

    /// Writes the definition and loads it unless the service is loaded.
    static func register() throws {
        try write()
        if job() == nil { _ = bootstrap() }
    }

    /// Unloads the service and deletes the definition. True when neither
    /// is left.
    @discardableResult
    static func unregister() -> Bool {
        if job() != nil { bootout() }
        if unlink(plistPath) != 0 && errno != ENOENT { return false }
        return job() == nil
    }

    @discardableResult
    static func launchctl(_ args: [String]) -> (status: Int32, output: String) {
        let p = Process()
        p.executableURL = URL(fileURLWithPath: "/bin/launchctl")
        p.arguments = args
        let pipe = Pipe()
        p.standardOutput = pipe
        p.standardError = pipe
        do { try p.run() } catch { return (-1, "\(error)") }
        let data = pipe.fileHandleForReading.readDataToEndOfFile()
        p.waitUntilExit()
        return (p.terminationStatus, String(decoding: data, as: UTF8.self))
    }
}
