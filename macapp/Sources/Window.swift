import AppKit
import WebKit

/// The console in AgentRelay's own window (需求第 89 条 A): a WKWebView on
/// the same page the browser shows, with the same one-time ticket. Nothing
/// of the page is kept on disk (a non-persistent data store): closing the
/// window ends the session, as closing the browser tab does.
///
/// The window's own title bar replaces the page's top bar (the page hides
/// it in the app, ar-app): the page sends its title and the status on the
/// right (op "title"). The web view does not run under the title bar: on
/// macOS 26 a title bar or toolbar over a web view blurs what is beneath
/// it, which hid the page's top bar.
final class ConsoleWindow: NSObject, NSWindowDelegate, WKNavigationDelegate, WKUIDelegate, WKScriptMessageHandler, WKDownloadDelegate {
    private var window: NSWindow?
    private var web: WKWebView?
    private var origin: URL?
    /// Asks AppDelegate for a new page address (a new ticket).
    private let ticket: () throws -> URL
    /// Called when the window opens or closes, to show the Dock icon and
    /// keep the app from quitting while it is open.
    private let changed: (Bool) -> Void
    private var downloads: [ObjectIdentifier: URL] = [:]
    /// The status at the right of the title bar.
    private let status = NSTextField(labelWithString: "")

    init(ticket: @escaping () throws -> URL, changed: @escaping (Bool) -> Void) {
        self.ticket = ticket
        self.changed = changed
    }

    var isOpen: Bool { window != nil }

    /// show brings the window to the front, opening it on url when there is
    /// none (or when reload is set: a page that expired).
    func show(_ url: URL, reload: Bool = false) {
        dispatchPrecondition(condition: .onQueue(.main))
        if let w = window, !reload {
            NSApp.activate(ignoringOtherApps: true)
            w.makeKeyAndOrderFront(nil)
            return
        }
        if window == nil { build() }
        origin = URL(string: "\(url.scheme ?? "http")://\(url.host ?? "127.0.0.1"):\(url.port ?? 80)")
        web?.load(URLRequest(url: url))
        changed(true)
        NSApp.activate(ignoringOtherApps: true)
        window?.makeKeyAndOrderFront(nil)
    }

    private func build() {
        let cfg = WKWebViewConfiguration()
        cfg.websiteDataStore = .nonPersistent()
        let uc = WKUserContentController()
        // The page lays out its top bar around the window's buttons.
        uc.addUserScript(WKUserScript(source: "document.documentElement.classList.add('ar-app')",
                                      injectionTime: .atDocumentStart, forMainFrameOnly: true))
        uc.add(WeakHandler(self), name: "agentrelay")
        cfg.userContentController = uc
        let web = WKWebView(frame: .zero, configuration: cfg)
        web.navigationDelegate = self
        web.uiDelegate = self
        web.allowsBackForwardNavigationGestures = false
        web.setValue(false, forKey: "drawsBackground")

        let screen = NSScreen.main?.visibleFrame ?? NSRect(x: 0, y: 0, width: 1440, height: 900)
        let size = NSSize(width: min(1440, screen.width - 40), height: min(940, screen.height - 40))
        let w = NSWindow(contentRect: NSRect(origin: .zero, size: size),
                         styleMask: [.titled, .closable, .miniaturizable, .resizable],
                         backing: .buffered, defer: false)
        w.title = "AgentRelay"
        w.titlebarAppearsTransparent = true
        if #available(macOS 11.0, *) { w.titlebarSeparatorStyle = .none }
        status.font = .systemFont(ofSize: 12)
        status.textColor = .secondaryLabelColor
        status.lineBreakMode = .byTruncatingHead
        let holder = NSView(frame: NSRect(x: 0, y: 0, width: 360, height: 28))
        status.frame = NSRect(x: 0, y: 6, width: 344, height: 16)
        status.alignment = .right
        status.autoresizingMask = [.width]
        holder.addSubview(status)
        let acc = NSTitlebarAccessoryViewController()
        acc.view = holder
        acc.layoutAttribute = .right
        w.addTitlebarAccessoryViewController(acc)
        w.minSize = NSSize(width: 960, height: 620)
        w.isReleasedWhenClosed = false
        w.delegate = self
        w.contentView = web
        w.backgroundColor = NSColor(name: nil) { a in
            a.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua
                ? NSColor(srgbRed: 0x0E / 255.0, green: 0x10 / 255.0, blue: 0x15 / 255.0, alpha: 1)
                : NSColor(srgbRed: 0xFB / 255.0, green: 0xFB / 255.0, blue: 0xFC / 255.0, alpha: 1)
        }
        w.center()
        w.setFrameAutosaveName("AgentRelayConsole")
        window = w
        self.web = web
    }

    /// reopen gets a new ticket and loads the page again (after the
    /// background restarted, or a page that expired).
    func reopen() {
        DispatchQueue.global().async {
            do {
                let url = try self.ticket()
                DispatchQueue.main.async { self.show(url, reload: true) }
            } catch {
                DispatchQueue.main.async {
                    let a = NSAlert()
                    a.messageText = "连不上 AgentRelay 的后台"
                    a.informativeText = "\(error)"
                    a.runModal()
                }
            }
        }
    }

    /// openInBrowser opens the page in the default browser (a new ticket).
    func openInBrowser() {
        DispatchQueue.global().async {
            if let url = try? self.ticket() { DispatchQueue.main.async { NSWorkspace.shared.open(url) } }
        }
    }

    func reload() { web?.reload() }

    /// stepAside hides the console window for a screenshot; true when it
    /// was showing (stepBack brings it back).
    func stepAside() -> Bool {
        guard let w = window, w.isVisible else { return false }
        w.orderOut(nil)
        return true
    }

    func stepBack() {
        guard let w = window else { return }
        w.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
    }

    // MARK: window

    func windowWillClose(_ notification: Notification) {
        web?.configuration.userContentController.removeScriptMessageHandler(forName: "agentrelay")
        web?.stopLoading()
        window?.contentView = nil
        web = nil
        window = nil
        changed(false)
    }

    // MARK: page → app

    func userContentController(_ uc: WKUserContentController, didReceive message: WKScriptMessage) {
        guard let body = message.body as? [String: Any], let op = body["op"] as? String else { return }
        switch op {
        case "theme":
            let v = body["value"] as? String
            window?.appearance = v == "dark" ? NSAppearance(named: .darkAqua) : v == "light" ? NSAppearance(named: .aqua) : nil
        case "title":
            if let t = body["title"] as? String, !t.isEmpty { window?.title = t }
            status.stringValue = (body["status"] as? String) ?? ""
        case "reopen":
            reopen()
        default:
            break
        }
    }

    // MARK: navigation

    private func ours(_ url: URL?) -> Bool {
        guard let u = url, let o = origin else { return false }
        return u.scheme == o.scheme && u.host == o.host && u.port == o.port
    }

    func webView(_ webView: WKWebView, decidePolicyFor action: WKNavigationAction,
                 decisionHandler: @escaping (WKNavigationActionPolicy) -> Void) {
        if action.shouldPerformDownload {
            decisionHandler(.download)
            return
        }
        if let u = action.request.url, !ours(u), u.scheme != "about" {
            // Links out of the console go to the default browser.
            if u.scheme == "http" || u.scheme == "https" || u.scheme == "mailto" { NSWorkspace.shared.open(u) }
            decisionHandler(.cancel)
            return
        }
        decisionHandler(.allow)
    }

    func webView(_ webView: WKWebView, decidePolicyFor response: WKNavigationResponse,
                 decisionHandler: @escaping (WKNavigationResponsePolicy) -> Void) {
        let attachment = ((response.response as? HTTPURLResponse)?.value(forHTTPHeaderField: "Content-Disposition") ?? "")
            .lowercased().hasPrefix("attachment")
        decisionHandler(attachment || !response.canShowMIMEType ? .download : .allow)
    }

    func webView(_ webView: WKWebView, navigationAction: WKNavigationAction, didBecome download: WKDownload) {
        download.delegate = self
    }

    func webView(_ webView: WKWebView, navigationResponse: WKNavigationResponse, didBecome download: WKDownload) {
        download.delegate = self
    }

    func webViewWebContentProcessDidTerminate(_ webView: WKWebView) {
        webView.reload()
    }

    // MARK: downloads (导出记录、诊断包): into 下载, then shown in Finder

    func download(_ download: WKDownload, decideDestinationUsing response: URLResponse, suggestedFilename: String,
                  completionHandler: @escaping (URL?) -> Void) {
        let dir = FileManager.default.urls(for: .downloadsDirectory, in: .userDomainMask).first
            ?? URL(fileURLWithPath: NSHomeDirectory()).appendingPathComponent("Downloads")
        let name = (suggestedFilename as NSString).lastPathComponent
        let base = (name as NSString).deletingPathExtension, ext = (name as NSString).pathExtension
        var url = dir.appendingPathComponent(name)
        var n = 2
        while FileManager.default.fileExists(atPath: url.path) {
            url = dir.appendingPathComponent(ext.isEmpty ? "\(base) \(n)" : "\(base) \(n).\(ext)")
            n += 1
        }
        downloads[ObjectIdentifier(download)] = url
        completionHandler(url)
    }

    func downloadDidFinish(_ download: WKDownload) {
        if let url = downloads.removeValue(forKey: ObjectIdentifier(download)) {
            NSWorkspace.shared.activateFileViewerSelecting([url])
        }
    }

    func download(_ download: WKDownload, didFailWithError error: Error, resumeData: Data?) {
        downloads.removeValue(forKey: ObjectIdentifier(download))
        let a = NSAlert()
        a.messageText = "没有下载成功"
        a.informativeText = error.localizedDescription
        a.runModal()
    }

    // MARK: the page's dialogs and file pickers

    func webView(_ webView: WKWebView, runJavaScriptAlertPanelWithMessage message: String,
                 initiatedByFrame frame: WKFrameInfo, completionHandler: @escaping () -> Void) {
        let a = NSAlert()
        a.messageText = message
        a.addButton(withTitle: "好")
        sheet(a) { _ in completionHandler() }
    }

    func webView(_ webView: WKWebView, runJavaScriptConfirmPanelWithMessage message: String,
                 initiatedByFrame frame: WKFrameInfo, completionHandler: @escaping (Bool) -> Void) {
        let a = NSAlert()
        a.messageText = message
        a.addButton(withTitle: "确定")
        a.addButton(withTitle: "取消")
        sheet(a) { completionHandler($0 == .alertFirstButtonReturn) }
    }

    func webView(_ webView: WKWebView, runJavaScriptTextInputPanelWithPrompt prompt: String, defaultText: String?,
                 initiatedByFrame frame: WKFrameInfo, completionHandler: @escaping (String?) -> Void) {
        let a = NSAlert()
        a.messageText = prompt
        let field = NSTextField(frame: NSRect(x: 0, y: 0, width: 280, height: 24))
        field.stringValue = defaultText ?? ""
        a.accessoryView = field
        a.addButton(withTitle: "确定")
        a.addButton(withTitle: "取消")
        sheet(a) { completionHandler($0 == .alertFirstButtonReturn ? field.stringValue : nil) }
    }

    func webView(_ webView: WKWebView, runOpenPanelWith parameters: WKOpenPanelParameters,
                 initiatedByFrame frame: WKFrameInfo, completionHandler: @escaping ([URL]?) -> Void) {
        let p = NSOpenPanel()
        p.canChooseFiles = true
        p.canChooseDirectories = parameters.allowsDirectories
        p.allowsMultipleSelection = parameters.allowsMultipleSelection
        guard let w = window else { completionHandler(p.runModal() == .OK ? p.urls : nil); return }
        p.beginSheetModal(for: w) { completionHandler($0 == .OK ? p.urls : nil) }
    }

    func webView(_ webView: WKWebView, createWebViewWith configuration: WKWebViewConfiguration,
                 for action: WKNavigationAction, windowFeatures: WKWindowFeatures) -> WKWebView? {
        // target=_blank: our own pages load here, others in the browser.
        if let u = action.request.url {
            if ours(u) { webView.load(action.request) } else { NSWorkspace.shared.open(u) }
        }
        return nil
    }

    private func sheet(_ a: NSAlert, _ done: @escaping (NSApplication.ModalResponse) -> Void) {
        if let w = window { a.beginSheetModal(for: w, completionHandler: done) } else { done(a.runModal()) }
    }
}

/// WeakHandler keeps the user content controller from retaining the window
/// controller (a retain cycle that would keep the page alive after close).
private final class WeakHandler: NSObject, WKScriptMessageHandler {
    weak var target: WKScriptMessageHandler?
    init(_ t: WKScriptMessageHandler) { target = t }
    func userContentController(_ uc: WKUserContentController, didReceive message: WKScriptMessage) {
        target?.userContentController(uc, didReceive: message)
    }
}
