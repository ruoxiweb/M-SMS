import SwiftUI

struct DevicesView: View {
    @EnvironmentObject var store: AppStore
    @State private var editingSlot: Slot?
    @State private var busySlotId: String?

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 20) {
                if store.slots.isEmpty {
                    emptyState
                } else {
                    let cols = store.slots.count <= 1
                        ? [GridItem(.flexible(maximum: 680), alignment: .leading)]
                        : [GridItem(.adaptive(minimum: 340, maximum: 520), spacing: 16)]

                    LazyVGrid(columns: cols, alignment: .leading, spacing: 16) {
                        ForEach(store.slots) { slot in
                            SlotCard(
                                slot: slot,
                                busy: busySlotId == slot.id,
                                onMessages: {
                                    store.msgSlotFilter = slot.id
                                    store.selectedTab = .messages
                                },
                                onEdit: { editingSlot = slot },
                                onConsole: {
                                    store.consoleSlotId = slot.id
                                    store.selectedTab = .console
                                },
                                onToggleVoWiFi: {
                                    busySlotId = slot.id
                                    Task {
                                        await store.toggleVoWiFi(slot: slot)
                                        busySlotId = nil
                                    }
                                },
                                onSimulate: {
                                    busySlotId = slot.id
                                    Task {
                                        await store.simulateSMS(slotId: slot.id)
                                        busySlotId = nil
                                    }
                                },
                                onReset: {
                                    busySlotId = slot.id
                                    Task {
                                        await store.resetSlot(id: slot.id)
                                        busySlotId = nil
                                    }
                                },
                                onDelete: {
                                    Task { await store.deleteSlot(id: slot.id) }
                                }
                            )
                        }
                    }
                }
            }
            .padding(24)
        }
        .navigationTitle("卡槽设备")
        .toolbar {
            ToolbarItemGroup(placement: .primaryAction) {
                Button {
                    Task { await store.refreshAll() }
                } label: {
                    Label("刷新", systemImage: "arrow.clockwise")
                }
                Menu {
                    Button {
                        Task { await store.createVirtualSlot(kind: "4g") }
                    } label: {
                        Label("模拟国内 4G VoLTE 卡", systemImage: "antenna.radiowaves.left.and.right")
                    }
                    Button {
                        Task { await store.createVirtualSlot(kind: "vowifi") }
                    } label: {
                        Label("模拟海外 VoWiFi 卡", systemImage: "wifi")
                    }
                } label: {
                    Label("添加模拟卡槽", systemImage: "plus")
                }
            }
        }
        .sheet(item: $editingSlot) { slot in
            SlotConfigSheet(slot: slot)
                .environmentObject(store)
        }
    }

    private var emptyState: some View {
        VStack(spacing: 14) {
            Image(systemName: "simcard.2")
                .font(.system(size: 40, weight: .light))
                .foregroundStyle(.secondary)
            Text("等待插入 4G 模组或 USB 读卡器")
                .font(.headline)
            Text("将 ML307A/Y、移远 4G 模组或 PC/SC 读卡器插入有源 USB Hub，M-SMS 会在 4 秒内自动发现并上线。")
                .font(.subheadline)
                .foregroundStyle(.secondary)
                .multilineTextAlignment(.center)
                .frame(maxWidth: 420)
            HStack(spacing: 10) {
                Button("模拟国内 4G 卡") {
                    Task { await store.createVirtualSlot(kind: "4g") }
                }
                Button("模拟海外 VoWiFi 卡") {
                    Task { await store.createVirtualSlot(kind: "vowifi") }
                }
            }
            .padding(.top, 4)
        }
        .frame(maxWidth: .infinity)
        .padding(.vertical, 64)
        .glassCard(cornerRadius: 18)
    }
}

private struct SlotCard: View {
    let slot: Slot
    let busy: Bool
    let onMessages: () -> Void
    let onEdit: () -> Void
    let onConsole: () -> Void
    let onToggleVoWiFi: () -> Void
    let onSimulate: () -> Void
    let onReset: () -> Void
    let onDelete: () -> Void

    private var vowifiActive: Bool {
        ["registered", "authenticating", "tunnel_up"].contains(slot.vowifi.imsState)
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            // Top Row
            HStack(alignment: .top, spacing: 12) {
                ZStack {
                    RoundedRectangle(cornerRadius: 11, style: .continuous)
                        .fill(
                            LinearGradient(
                                colors: slot.mode == "vowifi"
                                    ? [Color.cyan, Color.blue]
                                    : (slot.isOnline ? [Color.indigo, Color.blue] : [Color.gray.opacity(0.45), Color.gray.opacity(0.3)]),
                                startPoint: .topLeading,
                                endPoint: .bottomTrailing
                            )
                        )
                        .frame(width: 42, height: 42)
                        .shadow(color: (slot.mode == "vowifi" ? Color.cyan : Color.indigo).opacity(slot.isOnline ? 0.25 : 0), radius: 6, y: 3)
                    Image(systemName: slot.mode == "vowifi" ? "globe" : "antenna.radiowaves.left.and.right")
                        .font(.system(size: 17, weight: .semibold))
                        .foregroundStyle(.white)
                }

                VStack(alignment: .leading, spacing: 3) {
                    HStack(spacing: 6) {
                        Text(slot.displayName)
                            .font(.headline)
                            .lineLimit(1)
                        Button(action: onEdit) {
                            Image(systemName: "pencil")
                                .font(.caption2)
                                .foregroundStyle(.secondary)
                        }
                        .buttonStyle(.borderless)
                        .help("修改简称与备注")
                        if slot.virtual {
                            Text("虚拟")
                                .font(.caption2.weight(.medium))
                                .padding(.horizontal, 6)
                                .padding(.vertical, 2)
                                .background(Color.orange.opacity(0.16), in: Capsule())
                                .foregroundStyle(.orange)
                        }
                    }
                    if !slot.noteText.isEmpty {
                        Text(slot.noteText)
                            .font(.caption)
                            .foregroundStyle(.primary.opacity(0.75))
                            .lineLimit(1)
                    }
                    Text("\(slot.phoneNumber.isEmpty ? (slot.operator.isEmpty ? "未识别运营商" : slot.operator) : slot.phoneNumber) · \(slot.port)")
                        .font(.caption2)
                        .foregroundStyle(.secondary)
                        .lineLimit(1)
                }

                Spacer(minLength: 8)

                VStack(alignment: .trailing, spacing: 4) {
                    HStack(spacing: 5) {
                        SignalBarsView(percent: slot.signalPercent, online: slot.isOnline)
                        Circle()
                            .fill(slot.isOnline ? Color.green : (slot.status == "no_sim" ? Color.orange : Color.secondary.opacity(0.5)))
                            .frame(width: 7, height: 7)
                        Text(slot.isOnline ? "在线" : (slot.status == "no_sim" ? "未插卡" : "离线"))
                            .font(.caption.weight(.medium))
                            .foregroundStyle(slot.isOnline ? .green : .secondary)
                    }
                    if slot.unreadCount > 0 {
                        Text("\(slot.unreadCount) 条未读")
                            .font(.caption2.weight(.semibold))
                            .padding(.horizontal, 6)
                            .padding(.vertical, 2)
                            .background(Color.red.opacity(0.15), in: Capsule())
                            .foregroundStyle(.red)
                    }
                }
            }

            // Capability badges
            HStack(spacing: 6) {
                BadgePill(
                    icon: "cellularbars",
                    text: slot.networkType.isEmpty ? "Unknown" : slot.networkType,
                    tint: .secondary
                )
                if slot.imsRegistered {
                    BadgePill(icon: "checkmark.shield.fill", text: "VoLTE / IMS", tint: .green)
                } else if slot.volteEnabled {
                    BadgePill(icon: "phone.badge.waveform", text: "VoLTE", tint: .blue)
                }
                if slot.isVoWiFiMode {
                    BadgePill(
                        icon: slot.vowifi.cellularFallback ? "exclamationmark.triangle.fill" : "wifi",
                        text: vowifiStatusLabel(slot.vowifi),
                        tint: slot.vowifi.imsState == "registered"
                            ? .green
                            : (slot.vowifi.cellularFallback ? .orange : (slot.vowifi.imsState == "error" ? .red : .cyan))
                    )
                }
            }

            Divider()

            // Hardware metadata
            Grid(alignment: .leading, horizontalSpacing: 12, verticalSpacing: 5) {
                GridRow {
                    Text("模组").foregroundStyle(.secondary)
                    Text(slot.model.isEmpty ? "-" : slot.model)
                        .font(.system(.caption, design: .monospaced))
                        .frame(maxWidth: .infinity, alignment: .trailing)
                }
                GridRow {
                    Text("ICCID").foregroundStyle(.secondary)
                    Text(slot.maskedICCID)
                        .font(.system(.caption, design: .monospaced))
                        .frame(maxWidth: .infinity, alignment: .trailing)
                }
                if slot.isVoWiFiMode {
                    GridRow {
                        Text("ePDG").foregroundStyle(.secondary)
                        Text(slot.vowifi.epdgHost.isEmpty ? "未配置" : slot.vowifi.epdgHost)
                            .font(.system(.caption, design: .monospaced))
                            .lineLimit(1)
                            .truncationMode(.middle)
                            .frame(maxWidth: .infinity, alignment: .trailing)
                    }
                }
            }
            .font(.caption)

            Divider()

            // Actions
            HStack(spacing: 8) {
                Button("短信", action: onMessages)
                    .buttonStyle(.borderedProminent)
                    .controlSize(.small)

                if slot.isVoWiFiMode {
                    Button(vowifiActive ? "断开 VoWiFi" : "连接 VoWiFi", action: onToggleVoWiFi)
                        .buttonStyle(.bordered)
                        .tint(vowifiActive ? .red : .cyan)
                        .controlSize(.small)
                        .disabled(busy)
                }

                Button("配置", action: onEdit)
                    .buttonStyle(.bordered)
                    .controlSize(.small)

                Button("AT", action: onConsole)
                    .buttonStyle(.bordered)
                    .controlSize(.small)

                Spacer()

                Button(action: onSimulate) {
                    Image(systemName: "plus.message")
                }
                .buttonStyle(.borderless)
                .help("注入测试短信")
                .disabled(busy)

                Button(action: onReset) {
                    Image(systemName: "arrow.triangle.2.circlepath")
                }
                .buttonStyle(.borderless)
                .help("硬重启模组")
                .disabled(busy)

                if slot.virtual || slot.status == "offline" {
                    Button(role: .destructive, action: onDelete) {
                        Image(systemName: "trash")
                    }
                    .buttonStyle(.borderless)
                    .help("移除卡槽")
                }
            }
        }
        .padding(18)
        .glassCard(cornerRadius: 16, highlighted: slot.isOnline)
    }

    private func vowifiStatusLabel(_ vw: VoWiFiConfig) -> String {
        if vw.cellularFallback {
            return "蜂窝漫游兜底 (无数据)"
        }
        switch vw.imsState {
        case "registered":
            return vw.autoRadioSwitch ? "VoWiFi · 蜂窝已关" : "VoWiFi · IMS 就绪"
        case "authenticating":
            return vw.retryCount > 0 ? "VoWiFi 重试中 (\(vw.retryCount)/3)" : "EAP-AKA 握手中"
        case "tunnel_up":
            return "ePDG 已通"
        case "error":
            return vw.retryCount > 0 ? "VoWiFi 重试 \(vw.retryCount)/3" : "VoWiFi 失败"
        default:
            return "VoWiFi 未连"
        }
    }
}

private struct SignalBarsView: View {
    let percent: Int
    let online: Bool
    var body: some View {
        let active = !online ? 0 : (percent >= 75 ? 4 : percent >= 50 ? 3 : percent >= 25 ? 2 : percent > 0 ? 1 : 0)
        HStack(alignment: .bottom, spacing: 1.5) {
            ForEach(1...4, id: \.self) { i in
                RoundedRectangle(cornerRadius: 1)
                    .fill(i <= active ? Color.green : Color.secondary.opacity(0.25))
                    .frame(width: 3, height: CGFloat(i) * 3)
            }
        }
        .help("信号强度 \(percent)%")
    }
}

private struct BadgePill: View {
    let icon: String
    let text: String
    let tint: Color
    var body: some View {
        HStack(spacing: 4) {
            Image(systemName: icon)
                .font(.system(size: 10, weight: .semibold))
            Text(text)
                .font(.caption2.weight(.medium))
                .lineLimit(1)
        }
        .padding(.horizontal, 7)
        .padding(.vertical, 3)
        .background(tint.opacity(0.12), in: RoundedRectangle(cornerRadius: 6, style: .continuous))
        .foregroundStyle(tint == .secondary ? .secondary : tint)
    }
}

// MARK: - Native macOS Grouped Form Config Sheet

private struct SlotConfigSheet: View {
    @EnvironmentObject var store: AppStore
    @Environment(\.dismiss) var dismiss

    let slot: Slot
    @State private var alias: String
    @State private var note: String
    @State private var phone: String
    @State private var mode: String
    @State private var presetId: String
    @State private var epdgHost: String
    @State private var proxyURL: String
    @State private var autoRadioSwitch: Bool

    @State private var simInfo: SIMIdentity?
    @State private var probeResult: ProbeResult?
    @State private var busySim = false
    @State private var busyProbe = false

    init(slot: Slot) {
        self.slot = slot
        _alias = State(initialValue: slot.alias)
        _note = State(initialValue: slot.note ?? "")
        _phone = State(initialValue: slot.phoneNumber)
        _mode = State(initialValue: slot.mode.isEmpty ? "4g" : slot.mode)
        _presetId = State(initialValue: slot.vowifi.carrierPreset)
        _epdgHost = State(initialValue: slot.vowifi.epdgHost)
        _proxyURL = State(initialValue: slot.vowifi.proxyURL)
        _autoRadioSwitch = State(initialValue: slot.vowifi.autoRadioSwitch)
    }

    var body: some View {
        VStack(spacing: 0) {
            Form {
                Section("SIM 卡标识与备注") {
                    TextField("简称（显示在卡片/短信/转发标题）", text: $alias, prompt: Text("如：主号联通、美卡 Ultra"))
                    TextField("备注说明（可选）", text: $note, prompt: Text("如：8元保号 / 绑定美区 Apple ID"))
                    TextField("本机号码（可选）", text: $phone, prompt: Text("+86 / +1 ..."))
                    Picker("通道模式", selection: $mode) {
                        Text("4G 蜂窝（国内三网 / 漫游）").tag("4g")
                        Text("软件 VoWiFi（海外卡 · 路线 A）").tag("vowifi")
                        Text("双模（4G + VoWiFi）").tag("dual")
                    }
                }

                if mode == "vowifi" || mode == "dual" {
                    Section("路线 A · 软件 Wi-Fi Calling (ePDG + IMS)") {
                        Picker("运营商预设", selection: $presetId) {
                            Text("自定义 ePDG").tag("")
                            ForEach(store.presets) { p in
                                Text("[\(p.country)] \(p.name)").tag(p.id)
                            }
                        }
                        .onChange(of: presetId) { _, newVal in
                            if let found = store.presets.first(where: { $0.id == newVal }) {
                                epdgHost = found.epdgHost
                            }
                        }

                        TextField("ePDG 域名", text: $epdgHost)
                            .font(.system(.body, design: .monospaced))
                        TextField("独立代理 (socks5://127.0.0.1:7890)", text: $proxyURL)
                            .font(.system(.body, design: .monospaced))

                        Toggle("智能蜂窝切换（VoWiFi 正常自动关蜂窝，异常重试 3 次恢复漫游 · 禁数据）", isOn: $autoRadioSwitch)
                        Text("适用于支持蜂窝漫游与 Wi-Fi Calling 的海外卡：VoWiFi 注册成功后自动下发 AT+CFUN=4 关闭蜂窝避免漫游冲突；若异常且连续重连 3 次仍失败，自动关闭移动数据上下文并恢复纯短信蜂窝漫游兜底。")
                            .font(.caption2)
                            .foregroundStyle(.secondary)

                        HStack {
                            Button(busySim ? "读取中..." : "APDU 读取 SIM/ISIM 身份") {
                                busySim = true
                                Task {
                                    do {
                                        let info = try await store.readSIMIdentity(slotId: slot.id)
                                        simInfo = info
                                        if epdgHost.isEmpty && !info.epdgHost.isEmpty {
                                            epdgHost = info.epdgHost
                                        }
                                    } catch {
                                        store.notify(error.localizedDescription, isError: true)
                                    }
                                    busySim = false
                                }
                            }
                            .disabled(busySim)

                            Button(busyProbe ? "检测中..." : "检测 ePDG 与代理连通性") {
                                busyProbe = true
                                Task {
                                    do {
                                        probeResult = try await store.probeVoWiFi(slotId: slot.id, epdgHost: epdgHost, proxyURL: proxyURL)
                                    } catch {
                                        store.notify(error.localizedDescription, isError: true)
                                    }
                                    busyProbe = false
                                }
                            }
                            .disabled(busyProbe)
                        }

                        if let simInfo {
                            VStack(alignment: .leading, spacing: 3) {
                                Text("MCC/MNC: \(simInfo.mcc)/\(simInfo.mnc) (len=\(simInfo.mncLength))")
                                Text("USIM AID: \(simInfo.usimAid)")
                                Text("ISIM AID: \(simInfo.isimAid.isEmpty ? "(USIM 派生)" : simInfo.isimAid)")
                                Text("IMPI: \(simInfo.impi)")
                            }
                            .font(.system(.caption, design: .monospaced))
                            .foregroundStyle(.secondary)
                        }

                        if let pr = probeResult {
                            Label(
                                pr.ready ? "预检通过：\(pr.proxyNote)" : (pr.error ?? "预检未通过"),
                                systemImage: pr.ready ? "checkmark.circle.fill" : "exclamationmark.triangle.fill"
                            )
                            .font(.caption)
                            .foregroundStyle(pr.ready ? .green : .red)
                        }
                    }
                }
            }
            .formStyle(.grouped)

            Divider()
            HStack {
                Text(slot.id)
                    .font(.system(.caption, design: .monospaced))
                    .foregroundStyle(.tertiary)
                Spacer()
                Button("取消") { dismiss() }
                    .keyboardShortcut(.cancelAction)
                Button("保存配置") {
                    var vw = slot.vowifi
                    vw.enabled = (mode == "vowifi" || mode == "dual")
                    vw.carrierPreset = presetId
                    vw.epdgHost = epdgHost.trimmingCharacters(in: .whitespaces)
                    vw.proxyURL = proxyURL.trimmingCharacters(in: .whitespaces)
                    vw.autoRadioSwitch = autoRadioSwitch
                    Task {
                        if await store.updateSlot(
                            id: slot.id,
                            alias: alias.trimmingCharacters(in: .whitespaces),
                            note: note.trimmingCharacters(in: .whitespaces),
                            phone: phone.trimmingCharacters(in: .whitespaces),
                            mode: mode,
                            vowifi: vw
                        ) {
                            dismiss()
                        }
                    }
                }
                .keyboardShortcut(.defaultAction)
                .buttonStyle(.borderedProminent)
            }
            .padding(14)
        }
        .frame(width: 540, height: 560)
    }
}
