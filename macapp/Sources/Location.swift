import AppKit
import Foundation

/// Where the app runs and moving it to /Applications (design「macOS 分发
/// 及启动」, verification/task-1-v4.md P21).
enum Location {
    static let bundleName = "AgentRelay.app"

    static var systemApplications: URL { URL(fileURLWithPath: "/Applications", isDirectory: true) }
    static var userApplications: URL {
        URL(fileURLWithPath: NSHomeDirectory(), isDirectory: true).appendingPathComponent("Applications", isDirectory: true)
    }

    private typealias IsTranslocatedFn = @convention(c) (CFURL, UnsafeMutablePointer<Bool>, UnsafeMutablePointer<Unmanaged<CFError>?>?) -> UInt8
    private typealias OriginalPathFn = @convention(c) (CFURL, UnsafeMutablePointer<Unmanaged<CFError>?>?) -> Unmanaged<CFURL>?

    /// Whether url runs from App Translocation's temporary read-only copy
    /// (SecTranslocateIsTranslocatedURL), and where the user put the app.
    /// The functions are in Security.framework without a public header,
    /// so they are looked up with dlsym.
    static func translocation(of url: URL) -> (translocated: Bool, original: URL?) {
        guard let handle = dlopen("/System/Library/Frameworks/Security.framework/Security", RTLD_LAZY),
              let isSym = dlsym(handle, "SecTranslocateIsTranslocatedURL")
        else { return (false, nil) }
        let isTranslocated = unsafeBitCast(isSym, to: IsTranslocatedFn.self)
        var result = false
        guard isTranslocated(url as CFURL, &result, nil) != 0, result else { return (false, nil) }
        guard let originalSym = dlsym(handle, "SecTranslocateCreateOriginalPathForURL") else { return (true, nil) }
        let original = unsafeBitCast(originalSym, to: OriginalPathFn.self)
        guard let u = original(url as CFURL, nil)?.takeRetainedValue() else { return (true, nil) }
        return (true, u as URL)
    }

    static func isRecommended(_ url: URL) -> Bool {
        let p = url.standardizedFileURL.path
        return p == systemApplications.appendingPathComponent(bundleName).path
            || p == userApplications.appendingPathComponent(bundleName).path
    }

    /// The result of the app_location request.
    static func describe() -> [String: Any] {
        let bundle = Bundle.main.bundleURL
        let (translocated, original) = translocation(of: bundle)
        return [
            "path": bundle.path,
            "translocated": translocated,
            "original_path": original?.path ?? "",
            "recommended": !translocated && isRecommended(bundle),
        ]
    }

    enum MoveError: Error {
        case targetExists(String)
        case failed(String)
    }

    /// Moves the app (its original location when translocated) to
    /// /Applications: directly when the user may write there (admin
    /// users), otherwise after an administrator authorization through
    /// AppleScript's `with administrator privileges`, which needs no extra
    /// entitlement (NSWorkspace.requestAuthorization needs
    /// com.apple.developer.security.privileged-file-operations). When that
    /// is refused or fails it moves the app to ~/Applications. An existing
    /// AgentRelay.app at the target is never replaced.
    static func move() throws -> URL {
        let bundle = Bundle.main.bundleURL
        let (translocated, original) = translocation(of: bundle)
        guard let source = translocated ? original : bundle else {
            throw MoveError.failed("找不到应用原来的位置")
        }
        let fm = FileManager.default
        let system = systemApplications.appendingPathComponent(bundleName)
        if source.standardizedFileURL.path == system.path { return system }
        if fm.fileExists(atPath: system.path) { throw MoveError.targetExists(system.path) }
        if fm.isWritableFile(atPath: systemApplications.path) {
            do {
                try fm.moveItem(at: source, to: system)
                return system
            } catch {
                throw MoveError.failed(error.localizedDescription)
            }
        }
        if moveAsAdministrator(source, to: system), fm.fileExists(atPath: system.path) {
            return system
        }
        let user = userApplications.appendingPathComponent(bundleName)
        if source.standardizedFileURL.path == user.path { return user }
        if fm.fileExists(atPath: user.path) { throw MoveError.targetExists(user.path) }
        do {
            try fm.createDirectory(at: userApplications, withIntermediateDirectories: true)
            try fm.moveItem(at: source, to: user)
            return user
        } catch {
            throw MoveError.failed(error.localizedDescription)
        }
    }

    private static func moveAsAdministrator(_ source: URL, to target: URL) -> Bool {
        let command = "/bin/mv -n \(shellQuote(source.path)) \(shellQuote(target.path))"
        let script = "do shell script \(appleScriptQuote(command)) with administrator privileges"
        return DispatchQueue.main.sync {
            NSApp.activate(ignoringOtherApps: true)
            var error: NSDictionary?
            let ok = NSAppleScript(source: script)?.executeAndReturnError(&error) != nil
            return ok && error == nil
        }
    }

    /// Starts the moved copy once this process has exited, without the
    /// quarantine attribute so it is not translocated again (as LetsMove
    /// does), and quits.
    static func relaunch(_ target: URL) {
        let pid = ProcessInfo.processInfo.processIdentifier
        let q = shellQuote(target.path)
        let script = "while /bin/kill -0 \(pid) 2>/dev/null; do /bin/sleep 0.2; done; " +
            "/usr/bin/xattr -d -r com.apple.quarantine \(q) 2>/dev/null; /usr/bin/open \(q)"
        let p = Process()
        p.executableURL = URL(fileURLWithPath: "/bin/sh")
        p.arguments = ["-c", script]
        try? p.run()
        DispatchQueue.main.async { NSApp.terminate(nil) }
    }
}

func shellQuote(_ s: String) -> String {
    "'" + s.replacingOccurrences(of: "'", with: "'\\''") + "'"
}

func appleScriptQuote(_ s: String) -> String {
    "\"" + s.replacingOccurrences(of: "\\", with: "\\\\").replacingOccurrences(of: "\"", with: "\\\"") + "\""
}

/// realpath(3): the path with every symlink resolved, keeping /private
/// (URL.resolvingSymlinksInPath drops it), so it matches Go's
/// filepath.EvalSymlinks.
func realPath(_ path: String) -> String? {
    guard let r = realpath(path, nil) else { return nil }
    defer { free(r) }
    return String(cString: r)
}
