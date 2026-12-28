import AppKit
import Foundation
import UserNotifications

@MainActor
final class AppStore: ObservableObject {
    @Published var selectedTab: SidebarTab = .devices
    @Published var slots: [Slot] = []
    @Published var messages: [SMSMessage] = []
    @Published var forwarders: [Forwarder] = []
    @Published var forwardLogs: [ForwardLog] = []
    @Published var reportConfig = ReportConfig()
    @Published var presets: [CarrierPreset] = []
    @Published var pcsc = PCSCStatus(available: false, readers: [], error: nil)

    @Published var msgSlotFilter: String = "all"
    @Published var msgSearch: String = ""
    @Published var consoleSlotId: String = ""
    @Published var consoleLines: [ConsoleLine] = []

    @Published var wsConnected: Bool = false
    @Published var backendReady: Bool = false
    @Published var launchAtLogin: Bool = false
    @Published var toastText: String?
    @Published var toastIsError: Bool = false

    let listenAddr = "127.0.0.1:18787"
    var baseURL: URL { URL(string: "http://\(listenAddr)")! }

    private var backendProcess: Process?
    private var wsTask: URLSessionWebSocketTask?
    private var wsLoopTask: Task<Void, Never>?
    private var toastClearTask: Task<Void, Never>?

    var appSupportDir: URL {
        let base = FileManager.default.urls(for: .applicationSupportDirectory, in: .userDomainMask).first!
        return base.appendingPathComponent("M-SMS", isDirectory: true)
    }

    var launchAgentURL: URL {
        let base = FileManager.default.urls(for: .libraryDirectory, in: .userDomainMask).first!
        return base.appendingPathComponent("LaunchAgents/com.msms.desktop.plist")
    }

    var totalUnread: Int { slots.reduce(0) { $0 + $1.unreadCount } }
    var onlineCount: Int { slots.filter(\.isOnline).count }
    var vowifiCount: Int { slots.filter(\.isVoWiFiMode).count }
    var vowifiRegisteredCount: Int { slots.filter { $0.vowifi.imsState == "registered" }.count }

    var filteredMessages: [SMSMessage] {
        messages.filter { m in
            if msgSlotFilter != "all" && m.slotId != msgSlotFilter { return false }
            let q = msgSearch.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
            if !q.isEmpty {
                let hay = "\(m.peer) \(m.content) \(m.otpCode ?? "") \(m.slotAlias)".lowercased()
                if !hay.contains(q) { return false }
            }
            return true
        }
    }

    init() {
        launchAtLogin = FileManager.default.fileExists(atPath: launchAgentURL.path)
    }

    func bootstrap() {
        try? FileManager.default.createDirectory(at: appSupportDir, withIntermediateDirectories: true)
        requestNotificationPermission()
        Task {
            await startBackendIfNeeded()
            await refreshAll()
            startWebSocketLoop()
        }
    }

    func shutdown() {
        wsLoopTask?.cancel()
        wsTask?.cancel(with: .goingAway, reason: nil)
        guard let proc = backendProcess, proc.isRunning else { return }
        proc.terminate()
        let deadline = Date().addingTimeInterval(1.5)
        while proc.isRunning && Date() < deadline {
            Thread.sleep(forTimeInterval: 0.05)
        }
        if proc.isRunning {
            kill(proc.processIdentifier, SIGKILL)
        }
    }

    func notify(_ text: String, isError: Bool = false) {
        toastText = text
        toastIsError = isError
        toastClearTask?.cancel()
        toastClearTask = Task {
            try? await Task.sleep(nanoseconds: 2_800_000_000)
            if !Task.isCancelled && self.toastText == text {
                self.toastText = nil
            }
        }
    }

    func copyToClipboard(_ value: String, label: String = "已复制") {
        NSPasteboard.general.clearContents()
        NSPasteboard.general.setString(value, forType: .string)
        notify("\(label)：\(value)")
    }

    func toggleLaunchAtLogin() {
        let fm = FileManager.default
        if fm.fileExists(atPath: launchAgentURL.path) {
            try? fm.removeItem(at: launchAgentURL)
            launchAtLogin = false
            notify("已关闭开机自动启动")
        } else {
            let dir = launchAgentURL.deletingLastPathComponent()
            try? fm.createDirectory(at: dir, withIntermediateDirectories: true)
            let appPath = Bundle.main.bundlePath
            let plist = """
            <?xml version="1.0" encoding="UTF-8"?>
            <!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
            <plist version="1.0">
            <dict>
                <key>Label</key>
                <string>com.msms.desktop</string>
                <key>ProgramArguments</key>
                <array>
                    <string>/usr/bin/open</string>
                    <string>-a</string>
                    <string>\(appPath)</string>
                </array>
                <key>RunAtLoad</key>
                <true/>
            </dict>
            </plist>
            """
            try? plist.write(to: launchAgentURL, atomically: true, encoding: .utf8)
            launchAtLogin = true
            notify("已开启开机自动启动")
        }
    }

    func openDataFolder() {
        NSWorkspace.shared.open(appSupportDir)
    }

    func openWebUIInBrowser() {
        NSWorkspace.shared.open(baseURL)
    }

    // MARK: - Embedded Go Engine Lifecycle

    private func checkHealth() async -> Bool {
        var req = URLRequest(url: baseURL.appendingPathComponent("api/health"))
        req.timeoutInterval = 0.6
        guard let (_, resp) = try? await URLSession.shared.data(for: req),
              let http = resp as? HTTPURLResponse else {
            return false
        }
        return http.statusCode == 200
    }

    private func startBackendIfNeeded() async {
        if await checkHealth() {
            backendReady = true
            return
        }
        guard let binURL = Bundle.main.url(forResource: "msms", withExtension: nil) else {
            notify("应用包内未找到内置 Go 引擎 (msms)", isError: true)
            return
        }
        let dbPath = appSupportDir.appendingPathComponent("msms.db").path
        let logURL = appSupportDir.appendingPathComponent("msms.log")
        FileManager.default.createFile(atPath: logURL.path, contents: nil)
        let logHandle = try? FileHandle(forWritingTo: logURL)
        logHandle?.seekToEndOfFile()

        let proc = Process()
        proc.executableURL = binURL
        proc.arguments = ["--addr", listenAddr, "--db", dbPath]
        proc.currentDirectoryURL = appSupportDir
        if let lh = logHandle {
            proc.standardOutput = lh
            proc.standardError = lh
        }
        do {
            try proc.run()
            backendProcess = proc
        } catch {
            notify("启动内核失败：\(error.localizedDescription)", isError: true)
            return
        }

        for _ in 0..<25 {
            if await checkHealth() {
                backendReady = true
                return
            }
            try? await Task.sleep(nanoseconds: 200_000_000)
        }
        notify("等待内核响应超时", isError: true)
    }

    // MARK: - REST API

    private func request<T: Decodable>(_ path: String, method: String = "GET", body: Data? = nil) async throws -> T {
        let url = URL(string: "http://\(listenAddr)\(path)")!
        var req = URLRequest(url: url)
        req.httpMethod = method
        req.timeoutInterval = 15
        if let body {
            req.httpBody = body
            req.setValue("application/json", forHTTPHeaderField: "Content-Type")
        }
        let (data, resp) = try await URLSession.shared.data(for: req)
        guard let http = resp as? HTTPURLResponse else {
            throw NSError(domain: "MSMS", code: -1, userInfo: [NSLocalizedDescriptionKey: "无效响应"])
        }
        if http.statusCode < 200 || http.statusCode >= 300 {
            if let errObj = try? JSONSerialization.jsonObject(with: data) as? [String: String],
               let msg = errObj["error"] {
                throw NSError(domain: "MSMS", code: http.statusCode, userInfo: [NSLocalizedDescriptionKey: msg])
            }
            throw NSError(domain: "MSMS", code: http.statusCode, userInfo: [NSLocalizedDescriptionKey: "HTTP \(http.statusCode)"])
        }
        return try JSONDecoder().decode(T.self, from: data)
    }

    func refreshAll() async {
        await withTaskGroup(of: Void.self) { group in
            group.addTask { await self.loadSlots() }
            group.addTask { await self.loadMessages() }
            group.addTask { await self.loadForwarding() }
            group.addTask { await self.loadReportConfig() }
            group.addTask { await self.loadPresetsAndPCSC() }
        }
    }

    func loadReportConfig() async {
        if let cfg: ReportConfig = try? await request("/api/settings/reports") {
            reportConfig = cfg
        }
    }

    func saveReportConfig(_ cfg: ReportConfig) async {
        do {
            let body = try JSONEncoder().encode(cfg)
            let saved: ReportConfig = try await request("/api/settings/reports", method: "PUT", body: body)
            reportConfig = saved
            notify("状态报告设置已保存")
        } catch {
            notify("保存失败：\(error.localizedDescription)", isError: true)
        }
    }

    func sendDailyReportNow() async {
        struct Resp: Decodable {
            let status: String
            let channels: Int
        }
        do {
            let res: Resp = try await request("/api/reports/daily/send", method: "POST")
            if res.channels == 0 {
                notify("未发送：请先启用至少一个转发渠道", isError: true)
            } else {
                notify("在网状态报告已推送到 \(res.channels) 个渠道")
            }
            await loadForwarding()
        } catch {
            notify("发送失败：\(error.localizedDescription)", isError: true)
        }
    }

    func loadSlots() async {
        if let res: [Slot] = try? await request("/api/slots") {
            slots = res
            if consoleSlotId.isEmpty, let first = res.first {
                consoleSlotId = first.id
            }
        }
    }

    func loadMessages() async {
        if let res: [SMSMessage] = try? await request("/api/messages?limit=300") {
            messages = res
        }
    }

    func loadForwarding() async {
        if let fws: [Forwarder] = try? await request("/api/forwarders") {
            forwarders = fws
        }
        if let logs: [ForwardLog] = try? await request("/api/forward-logs") {
            forwardLogs = logs
        }
    }

    func loadPresetsAndPCSC() async {
        if let ps: [CarrierPreset] = try? await request("/api/vowifi/presets") {
            presets = ps
        }
        if let p: PCSCStatus = try? await request("/api/pcsc/readers") {
            pcsc = p
        }
    }

    func createVirtualSlot(kind: String) async {
        do {
            let body = try JSONSerialization.data(withJSONObject: ["kind": kind])
            let sl: Slot = try await request("/api/slots/virtual", method: "POST", body: body)
            notify("已添加虚拟卡槽：\(sl.displayName)")
            await loadSlots()
        } catch {
            notify(error.localizedDescription, isError: true)
        }
    }

    func updateSlot(id: String, alias: String, note: String, phone: String, mode: String, vowifi: VoWiFiConfig) async -> Bool {
        struct Payload: Encodable {
            let alias: String
            let note: String
            let phone_number: String
            let mode: String
            let vowifi: VoWiFiConfig
        }
        do {
            let body = try JSONEncoder().encode(Payload(alias: alias, note: note, phone_number: phone, mode: mode, vowifi: vowifi))
            let _: Slot = try await request("/api/slots/\(id.addingPercentEncoding(withAllowedCharacters: .urlPathAllowed) ?? id)", method: "PATCH", body: body)
            notify("卡槽配置已保存")
            await loadSlots()
            await loadMessages()
            return true
        } catch {
            notify(error.localizedDescription, isError: true)
            return false
        }
    }

    func deleteSlot(id: String) async {
        do {
            let _: [String: String] = try await request("/api/slots/\(id.addingPercentEncoding(withAllowedCharacters: .urlPathAllowed) ?? id)", method: "DELETE")
            notify("已移除卡槽")
            await loadSlots()
        } catch {
            notify(error.localizedDescription, isError: true)
        }
    }

    func resetSlot(id: String) async {
        do {
            let _: [String: String] = try await request("/api/slots/\(id.addingPercentEncoding(withAllowedCharacters: .urlPathAllowed) ?? id)/reset", method: "POST")
            notify("已触发硬重启指令")
        } catch {
            notify(error.localizedDescription, isError: true)
        }
    }

    func simulateSMS(slotId: String) async {
        do {
            let body = try JSONSerialization.data(withJSONObject: [:])
            let _: SMSMessage = try await request("/api/slots/\(slotId.addingPercentEncoding(withAllowedCharacters: .urlPathAllowed) ?? slotId)/simulate", method: "POST", body: body)
            notify("已注入测试短信")
        } catch {
            notify(error.localizedDescription, isError: true)
        }
    }

    func sendSMS(slotId: String, recipient: String, content: String) async -> Bool {
        do {
            let body = try JSONSerialization.data(withJSONObject: ["recipient": recipient, "content": content])
            let _: SMSMessage = try await request("/api/slots/\(slotId.addingPercentEncoding(withAllowedCharacters: .urlPathAllowed) ?? slotId)/send", method: "POST", body: body)
            notify("短信已发送")
            await loadMessages()
            return true
        } catch {
            notify(error.localizedDescription, isError: true)
            return false
        }
    }

    func markRead(slotId: String) async {
        let body = try? JSONSerialization.data(withJSONObject: ["slot_id": slotId])
        let _: [String: String]? = try? await request("/api/messages/read", method: "POST", body: body)
        await loadMessages()
        await loadSlots()
    }

    func markMessageRead(_ msg: SMSMessage) async {
        guard !msg.isRead else { return }
        // Optimistic instant local update for snappy macOS feel
        if let idx = messages.firstIndex(where: { $0.id == msg.id }) {
            messages[idx].isRead = true
        }
        if let sidx = slots.firstIndex(where: { $0.id == msg.slotId }), slots[sidx].unreadCount > 0 {
            slots[sidx].unreadCount -= 1
        }
        let _: [String: String]? = try? await request("/api/messages/\(msg.id)/read", method: "POST")
    }

    func readSIMIdentity(slotId: String) async throws -> SIMIdentity {
        return try await request("/api/slots/\(slotId.addingPercentEncoding(withAllowedCharacters: .urlPathAllowed) ?? slotId)/sim-info")
    }

    func probeVoWiFi(slotId: String, epdgHost: String, proxyURL: String) async throws -> ProbeResult {
        let body = try JSONSerialization.data(withJSONObject: ["epdg_host": epdgHost, "proxy_url": proxyURL])
        return try await request("/api/slots/\(slotId.addingPercentEncoding(withAllowedCharacters: .urlPathAllowed) ?? slotId)/vowifi/probe", method: "POST", body: body)
    }

    func toggleVoWiFi(slot: Slot) async {
        let active = ["registered", "authenticating", "tunnel_up"].contains(slot.vowifi.imsState)
        let action = active ? "disconnect" : "connect"
        do {
            let _: [String: String] = try await request("/api/slots/\(slot.id.addingPercentEncoding(withAllowedCharacters: .urlPathAllowed) ?? slot.id)/vowifi/\(action)", method: "POST")
            notify(active ? "已断开 VoWiFi 隧道" : "正在发起 ePDG + IMS 握手...")
            await loadSlots()
        } catch {
            notify(error.localizedDescription, isError: true)
        }
    }

    func execAT(slotId: String, command: String) async {
        let trimmed = command.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return }
        appendConsole(slotId: slotId, dir: "tx", text: trimmed)
        do {
            let body = try JSONSerialization.data(withJSONObject: ["command": trimmed])
            let res: [String: String] = try await request("/api/slots/\(slotId.addingPercentEncoding(withAllowedCharacters: .urlPathAllowed) ?? slotId)/at", method: "POST", body: body)
            appendConsole(slotId: slotId, dir: "rx", text: res["response"] ?? "(empty)")
        } catch {
            appendConsole(slotId: slotId, dir: "err", text: error.localizedDescription)
        }
    }

    func saveForwarder(_ fw: Forwarder) async -> Bool {
        do {
            let body = try JSONEncoder().encode(fw)
            let _: Forwarder = try await request("/api/forwarders", method: "POST", body: body)
            notify("转发渠道已保存")
            await loadForwarding()
            return true
        } catch {
            notify(error.localizedDescription, isError: true)
            return false
        }
    }

    func deleteForwarder(id: String) async {
        do {
            let _: [String: String] = try await request("/api/forwarders/\(id.addingPercentEncoding(withAllowedCharacters: .urlPathAllowed) ?? id)", method: "DELETE")
            notify("已删除转发渠道")
            await loadForwarding()
        } catch {
            notify(error.localizedDescription, isError: true)
        }
    }

    func testForwarder(_ fw: Forwarder) async {
        do {
            let _: [String: String] = try await request("/api/forwarders/\(fw.id.addingPercentEncoding(withAllowedCharacters: .urlPathAllowed) ?? fw.id)/test", method: "POST")
            notify("测试消息已发送到「\(fw.name)」")
        } catch {
            notify("发送失败：\(error.localizedDescription)", isError: true)
        }
    }

    private func appendConsole(slotId: String, dir: String, text: String) {
        let df = DateFormatter()
        df.dateFormat = "HH:mm:ss"
        let line = ConsoleLine(slotId: slotId, dir: dir, text: text, time: df.string(from: Date()))
        consoleLines.append(line)
        if consoleLines.count > 300 {
            consoleLines.removeFirst(consoleLines.count - 300)
        }
    }

    // MARK: - Live WebSocket Event Stream

    private func startWebSocketLoop() {
        wsLoopTask?.cancel()
        wsLoopTask = Task {
            while !Task.isCancelled {
                let wsURL = URL(string: "ws://\(listenAddr)/ws")!
                let task = URLSession.shared.webSocketTask(with: wsURL)
                wsTask = task
                task.resume()
                wsConnected = true

                while !Task.isCancelled {
                    do {
                        let msg = try await task.receive()
                        if case .string(let text) = msg, let data = text.data(using: .utf8) {
                            await handleWSEvent(data)
                        }
                    } catch {
                        wsConnected = false
                        break
                    }
                }
                task.cancel(with: .goingAway, reason: nil)
                try? await Task.sleep(nanoseconds: 2_500_000_000)
            }
        }
    }

    private func handleWSEvent(_ data: Data) async {
        guard let obj = try? JSONSerialization.jsonObject(with: data) as? [String: Any],
              let type = obj["type"] as? String else { return }

        switch type {
        case "slot_update", "slot_deleted":
            await loadSlots()
        case "message_new":
            await loadMessages()
            await loadSlots()
            if let payload = obj["payload"],
               let pData = try? JSONSerialization.data(withJSONObject: payload),
               let sms = try? JSONDecoder().decode(SMSMessage.self, from: pData),
               sms.direction == "in" {
                deliverSystemNotification(for: sms)
            }
        case "message_update":
            await loadMessages()
        case "forward_log":
            await loadForwarding()
        case "at_log":
            if let payload = obj["payload"] as? [String: String],
               let line = payload["line"],
               let sid = payload["slot_id"] {
                let dir = payload["dir"] == "tx" ? "tx" : "rx"
                appendConsole(slotId: sid, dir: dir, text: line)
            }
        case "system_notice":
            if let payload = obj["payload"] as? [String: String],
               let title = payload["title"] {
                let body = payload["body"] ?? ""
                deliverGenericNotification(title: title, body: body)
                notify(title)
            }
        default:
            break
        }
    }

    private func deliverGenericNotification(title: String, body: String) {
        let content = UNMutableNotificationContent()
        content.title = title
        content.body = body
        content.sound = .default
        let req = UNNotificationRequest(identifier: "msms-notice-\(UUID().uuidString)", content: content, trigger: nil)
        UNUserNotificationCenter.current().add(req)
    }

    // MARK: - Native macOS Notifications with 1-Click Copy OTP Action

    private func requestNotificationPermission() {
        let center = UNUserNotificationCenter.current()
        let copyAction = UNNotificationAction(
            identifier: "COPY_OTP",
            title: "复制验证码",
            options: []
        )
        let cat = UNNotificationCategory(
            identifier: "SMS_OTP",
            actions: [copyAction],
            intentIdentifiers: [],
            options: []
        )
        center.setNotificationCategories([cat])
        center.requestAuthorization(options: [.alert, .sound, .badge]) { _, _ in }
    }

    private func deliverSystemNotification(for sms: SMSMessage) {
        let content = UNMutableNotificationContent()
        let slotName = sms.slotAlias.isEmpty ? sms.slotId : sms.slotAlias
        if let otp = sms.otpCode, !otp.isEmpty {
            content.title = "[\(slotName)] 验证码 \(otp)"
            content.categoryIdentifier = "SMS_OTP"
            content.userInfo = ["otp": otp]
        } else {
            content.title = "[\(slotName)] 新短信 · \(sms.peer)"
        }
        content.subtitle = "来自 \(sms.peer) (\(sms.channel.uppercased()))"
        content.body = sms.content
        content.sound = .default

        let req = UNNotificationRequest(identifier: "msms-\(sms.id)", content: content, trigger: nil)
        UNUserNotificationCenter.current().add(req)
    }
}
