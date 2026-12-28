import SwiftUI

struct ForwardersView: View {
    @EnvironmentObject var store: AppStore
    @State private var editingForwarder: Forwarder?
    @State private var showNew = false
    @State private var sendingReport = false

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 20) {
                // Status Report & Device Online/Offline Alerts Card
                VStack(alignment: .leading, spacing: 12) {
                    HStack {
                        Label("状态报告与设备通知", systemImage: "bell.badge")
                            .font(.subheadline.weight(.semibold))
                        Spacer()
                        Button {
                            sendingReport = true
                            Task {
                                await store.sendDailyReportNow()
                                sendingReport = false
                            }
                        } label: {
                            Label(sendingReport ? "发送中..." : "立即发送状态报告", systemImage: "paperplane.fill")
                        }
                        .buttonStyle(.borderedProminent)
                        .controlSize(.small)
                        .disabled(sendingReport)
                    }

                    Text("通过下方已启用的转发渠道，自动推送每日在网状态汇总、设备上线/离线报告及 VoWiFi 切换蜂窝兜底告警。")
                        .font(.caption)
                        .foregroundStyle(.secondary)

                    Divider()

                    HStack(spacing: 12) {
                        Toggle(
                            "定时每日在网状态报告",
                            isOn: Binding(
                                get: { store.reportConfig.dailyEnabled },
                                set: { val in
                                    var next = store.reportConfig
                                    next.dailyEnabled = val
                                    Task { await store.saveReportConfig(next) }
                                }
                            )
                        )
                        .toggleStyle(.switch)
                        Spacer()
                        HStack(spacing: 6) {
                            Text("每天时间")
                                .font(.caption)
                                .foregroundStyle(.secondary)
                            TextField(
                                "09:00",
                                text: Binding(
                                    get: { store.reportConfig.dailyTime },
                                    set: { store.reportConfig.dailyTime = $0 }
                                )
                            )
                            .textFieldStyle(.roundedBorder)
                            .font(.system(.caption, design: .monospaced))
                            .frame(width: 68)
                            .onSubmit {
                                Task { await store.saveReportConfig(store.reportConfig) }
                            }
                            Button("保存时间") {
                                Task { await store.saveReportConfig(store.reportConfig) }
                            }
                            .buttonStyle(.bordered)
                            .controlSize(.small)
                        }
                    }

                    HStack(spacing: 24) {
                        Toggle(
                            "设备已连接报告",
                            isOn: Binding(
                                get: { store.reportConfig.notifyDeviceOnline },
                                set: { val in
                                    var next = store.reportConfig
                                    next.notifyDeviceOnline = val
                                    Task { await store.saveReportConfig(next) }
                                }
                            )
                        )
                        .toggleStyle(.switch)

                        Toggle(
                            "设备已离线报告",
                            isOn: Binding(
                                get: { store.reportConfig.notifyDeviceOffline },
                                set: { val in
                                    var next = store.reportConfig
                                    next.notifyDeviceOffline = val
                                    Task { await store.saveReportConfig(next) }
                                }
                            )
                        )
                        .toggleStyle(.switch)

                        Toggle(
                            "VoWiFi 异常兜底告警",
                            isOn: Binding(
                                get: { store.reportConfig.notifyVoWiFiAlert },
                                set: { val in
                                    var next = store.reportConfig
                                    next.notifyVoWiFiAlert = val
                                    Task { await store.saveReportConfig(next) }
                                }
                            )
                        )
                        .toggleStyle(.switch)
                        Spacer()
                    }
                    .font(.caption)
                }
                .padding(16)
                .glassCard(cornerRadius: 16)

                if store.forwarders.isEmpty {
                    VStack(spacing: 10) {
                        Image(systemName: "paperplane")
                            .font(.system(size: 36, weight: .light))
                            .foregroundStyle(.secondary)
                        Text("尚未配置转发渠道")
                            .font(.headline)
                        Text("支持 Telegram、飞书、企业微信、钉钉、Bark (iOS) 与自定义 Webhook。")
                            .font(.caption)
                            .foregroundStyle(.secondary)
                        Button("新增转发渠道") { showNew = true }
                            .buttonStyle(.borderedProminent)
                            .padding(.top, 4)
                    }
                    .frame(maxWidth: .infinity)
                    .padding(.vertical, 48)
                    .glassCard(cornerRadius: 16)
                } else {
                    LazyVGrid(columns: [GridItem(.adaptive(minimum: 320, maximum: 500), spacing: 14)], spacing: 14) {
                        ForEach(store.forwarders) { fw in
                            ForwarderCard(
                                fw: fw,
                                slotNames: slotScopeText(fw),
                                onToggle: { enabled in
                                    var updated = fw
                                    updated.enabled = enabled
                                    Task { _ = await store.saveForwarder(updated) }
                                },
                                onTest: { Task { await store.testForwarder(fw) } },
                                onEdit: { editingForwarder = fw },
                                onDelete: { Task { await store.deleteForwarder(id: fw.id) } }
                            )
                        }
                    }
                }

                // Recent delivery logs (frosted glass container)
                VStack(alignment: .leading, spacing: 10) {
                    Label("最近投递日志 (\(store.forwardLogs.count))", systemImage: "clock.arrow.circlepath")
                        .font(.subheadline.weight(.semibold))
                    Divider()
                    if store.forwardLogs.isEmpty {
                        Text("暂无投递记录")
                            .font(.caption)
                            .foregroundStyle(.secondary)
                            .frame(maxWidth: .infinity, alignment: .center)
                            .padding(.vertical, 20)
                    } else {
                        VStack(spacing: 0) {
                            ForEach(store.forwardLogs.prefix(30)) { log in
                                HStack(spacing: 10) {
                                    Image(systemName: log.status == "ok" ? "checkmark.circle.fill" : "xmark.circle.fill")
                                        .foregroundStyle(log.status == "ok" ? .green : .red)
                                    Text(log.forwarderName)
                                        .font(.caption.weight(.medium))
                                    Text(log.messageId > 0 ? "SMS #\(log.messageId)" : "系统报告")
                                        .font(.caption)
                                        .foregroundStyle(.secondary)
                                    if let err = log.error, !err.isEmpty {
                                        Text(err)
                                            .font(.caption)
                                            .foregroundStyle(.red)
                                            .lineLimit(1)
                                    }
                                    Spacer()
                                    Text(log.shortTime)
                                        .font(.system(.caption, design: .monospaced))
                                        .foregroundStyle(.secondary)
                                }
                                .padding(.vertical, 6)
                                .padding(.horizontal, 4)
                                Divider()
                            }
                        }
                    }
                }
                .padding(16)
                .glassCard(cornerRadius: 16)
            }
            .padding(24)
        }
        .navigationTitle("转发渠道")
        .toolbar {
            ToolbarItem(placement: .primaryAction) {
                Button { showNew = true } label: {
                    Label("新增渠道", systemImage: "plus")
                }
            }
        }
        .sheet(isPresented: $showNew) {
            ForwarderEditSheet(
                forwarder: Forwarder(id: "", name: "", type: "telegram", enabled: true, slotIds: [], keywordFilter: "", config: [:])
            )
            .environmentObject(store)
        }
        .sheet(item: $editingForwarder) { fw in
            ForwarderEditSheet(forwarder: fw)
                .environmentObject(store)
        }
    }

    private func slotScopeText(_ fw: Forwarder) -> String {
        if fw.slotIds.isEmpty { return "全部卡槽" }
        return fw.slotIds.map { id in
            store.slots.first(where: { $0.id == id })?.displayName ?? id
        }.joined(separator: ", ")
    }
}

private struct ForwarderCard: View {
    let fw: Forwarder
    let slotNames: String
    let onToggle: (Bool) -> Void
    let onTest: () -> Void
    let onEdit: () -> Void
    let onDelete: () -> Void

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            HStack {
                VStack(alignment: .leading, spacing: 3) {
                    HStack(spacing: 6) {
                        Text(fw.name).font(.headline)
                        Text(fw.type.uppercased())
                            .font(.caption2.weight(.bold))
                            .padding(.horizontal, 6)
                            .padding(.vertical, 2)
                            .background(Color.accentColor.opacity(0.14), in: RoundedRectangle(cornerRadius: 5))
                            .foregroundStyle(Color.accentColor)
                    }
                    Text("范围：\(slotNames)\(fw.keywordFilter.isEmpty ? "" : " · 关键词：\(fw.keywordFilter)")")
                        .font(.caption)
                        .foregroundStyle(.secondary)
                        .lineLimit(1)
                }
                Spacer()
                Toggle("", isOn: Binding(get: { fw.enabled }, set: onToggle))
                    .labelsHidden()
                    .toggleStyle(.switch)
            }
            Divider()
            HStack {
                Button("发送测试", action: onTest)
                    .buttonStyle(.borderedProminent)
                    .controlSize(.small)
                Button("编辑", action: onEdit)
                    .buttonStyle(.bordered)
                    .controlSize(.small)
                Spacer()
                Button(role: .destructive, action: onDelete) {
                    Image(systemName: "trash")
                }
                .buttonStyle(.borderless)
            }
        }
        .padding(16)
        .glassCard(cornerRadius: 14, highlighted: fw.enabled)
    }
}

private struct ForwarderEditSheet: View {
    @EnvironmentObject var store: AppStore
    @Environment(\.dismiss) var dismiss

    @State var fw: Forwarder

    init(forwarder: Forwarder) {
        _fw = State(initialValue: forwarder)
    }

    private func cfgBinding(_ key: String) -> Binding<String> {
        Binding(
            get: { fw.config[key] ?? "" },
            set: { fw.config[key] = $0 }
        )
    }

    var body: some View {
        VStack(spacing: 0) {
            Form {
                Section("基本配置") {
                    TextField("渠道名称", text: $fw.name)
                    Picker("渠道类型", selection: $fw.type) {
                        Text("Telegram Bot").tag("telegram")
                        Text("飞书机器人").tag("feishu")
                        Text("企业微信机器人").tag("wecom")
                        Text("钉钉机器人").tag("dingtalk")
                        Text("Bark (iOS 推送)").tag("bark")
                        Text("自定义 Webhook").tag("webhook")
                    }
                    Toggle("启用该渠道", isOn: $fw.enabled)
                }

                Section("鉴权与地址") {
                    switch fw.type {
                    case "telegram":
                        TextField("Bot Token", text: cfgBinding("bot_token"))
                        TextField("Chat ID", text: cfgBinding("chat_id"))
                        TextField("自定义 API 反代（可选）", text: cfgBinding("api_base"))
                    case "feishu":
                        TextField("Webhook URL", text: cfgBinding("webhook_url"))
                        TextField("签名密钥（可选）", text: cfgBinding("secret"))
                    case "wecom":
                        TextField("Webhook URL", text: cfgBinding("webhook_url"))
                    case "dingtalk":
                        TextField("Webhook URL", text: cfgBinding("webhook_url"))
                        TextField("加签 Secret（可选）", text: cfgBinding("secret"))
                    case "bark":
                        TextField("Device Key", text: cfgBinding("device_key"))
                        TextField("服务器地址（可选）", text: cfgBinding("server_url"))
                    default:
                        TextField("POST URL", text: cfgBinding("url"))
                        TextField("Authorization Header（可选）", text: cfgBinding("auth_header"))
                    }
                }

                Section("过滤规则") {
                    TextField("关键词（逗号分隔，留空全部转发）", text: $fw.keywordFilter)
                }
            }
            .formStyle(.grouped)

            Divider()
            HStack {
                Spacer()
                Button("取消") { dismiss() }
                    .keyboardShortcut(.cancelAction)
                Button("保存渠道") {
                    Task {
                        if await store.saveForwarder(fw) {
                            dismiss()
                        }
                    }
                }
                .keyboardShortcut(.defaultAction)
                .buttonStyle(.borderedProminent)
                .disabled(fw.name.trimmingCharacters(in: .whitespaces).isEmpty)
            }
            .padding(14)
        }
        .frame(width: 480, height: 460)
    }
}
