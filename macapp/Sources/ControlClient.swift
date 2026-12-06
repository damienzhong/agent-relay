import Darwin
import Foundation

/// The application data directory: AGENTRELAY_DATA_DIR (development) or
/// ~/Library/Application Support/AgentRelay, as in internal/app.
func dataDirectory() -> String {
    if let dir = ProcessInfo.processInfo.environment["AGENTRELAY_DATA_DIR"], !dir.isEmpty {
        return dir
    }
    return (NSHomeDirectory() as NSString).appendingPathComponent("Library/Application Support/AgentRelay")
}

enum ControlError: Error, CustomStringConvertible {
    /// Nothing listens on control.sock.
    case notRunning
    case io(String)
    /// A reply with ok false: the error code and message of internal/control.
    case reply(code: String, message: String)

    var description: String {
        switch self {
        case .notRunning: return "后台没有运行"
        case .io(let what): return "连接后台出错：\(what)"
        case .reply(let code, let message): return message.isEmpty ? code : message
        }
    }
}

/// One request line to control.sock, one reply line back
/// (internal/control/protocol.go).
struct ControlClient {
    let path: String

    func call(_ request: [String: Any], timeout: TimeInterval) throws -> [String: Any] {
        let fd = socket(AF_UNIX, SOCK_STREAM, 0)
        guard fd >= 0 else { throw ControlError.io("socket: \(errnoText())") }
        defer { close(fd) }
        var on: Int32 = 1
        setsockopt(fd, SOL_SOCKET, SO_NOSIGPIPE, &on, socklen_t(MemoryLayout<Int32>.size))
        var tv = timeval(tv_sec: Int(timeout), tv_usec: Int32((timeout - floor(timeout)) * 1_000_000))
        setsockopt(fd, SOL_SOCKET, SO_RCVTIMEO, &tv, socklen_t(MemoryLayout<timeval>.size))
        setsockopt(fd, SOL_SOCKET, SO_SNDTIMEO, &tv, socklen_t(MemoryLayout<timeval>.size))

        var addr = sockaddr_un()
        addr.sun_family = sa_family_t(AF_UNIX)
        let bytes = Array(path.utf8)
        guard bytes.count < MemoryLayout.size(ofValue: addr.sun_path) else {
            throw ControlError.io("socket path too long")
        }
        withUnsafeMutableBytes(of: &addr.sun_path) { buf in
            buf.copyBytes(from: bytes)
            buf[bytes.count] = 0
        }
        addr.sun_len = UInt8(MemoryLayout<sockaddr_un>.size)
        let rc = withUnsafePointer(to: &addr) {
            $0.withMemoryRebound(to: sockaddr.self, capacity: 1) {
                connect(fd, $0, socklen_t(MemoryLayout<sockaddr_un>.size))
            }
        }
        if rc != 0 {
            if errno == ENOENT || errno == ECONNREFUSED { throw ControlError.notRunning }
            throw ControlError.io("connect: \(errnoText())")
        }

        var data = try JSONSerialization.data(withJSONObject: request)
        data.append(0x0A)
        data.withUnsafeBytes { raw in
            var off = 0
            while off < raw.count {
                let n = write(fd, raw.baseAddress! + off, raw.count - off)
                // A refused peer gets its reply before the server reads.
                if n <= 0 { break }
                off += n
            }
        }

        var reply = Data()
        var buf = [UInt8](repeating: 0, count: 64 * 1024)
        while true {
            let n = read(fd, &buf, buf.count)
            if n < 0 { throw ControlError.io("read: \(errnoText())") }
            if n == 0 { break }
            reply.append(contentsOf: buf[0..<n])
            if buf[0..<n].contains(0x0A) { break }
            if reply.count > 4 << 20 { throw ControlError.io("reply too long") }
        }
        guard let line = reply.split(separator: 0x0A).first,
              let obj = try JSONSerialization.jsonObject(with: Data(line)) as? [String: Any]
        else { throw ControlError.io("bad reply") }
        if (obj["ok"] as? Bool) != true {
            throw ControlError.reply(code: obj["error"] as? String ?? "", message: obj["message"] as? String ?? "")
        }
        return obj
    }
}

func errnoText() -> String { String(cString: strerror(errno)) }
