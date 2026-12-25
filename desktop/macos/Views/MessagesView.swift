import SwiftUI

struct MessagesView: View {
    @EnvironmentObject var store: AppStore
    @State private var showComposer = false

    var body: some View {
        VStack(spacing: 0) {
            // Glass slot filter bar
            ScrollView(.horizontal, showsIndicators: false) {
                HStack(spacing: 8) {
                    FilterChip(
                        title: "全部卡槽",
                        badge: store.totalUnread,
                        selected: store.msgSlotFilter == "all"
                    ) {
                        withAnimation(.snappy(duration: 0.18)) { store.msgSlotFilter = "all" }
                    }
                    ForEach(store.slots) { sl in
                        FilterChip(
                            title: sl.displayName,
                            badge: sl.unreadCount,
                            selected: store.msgSlotFilter == sl.id
                        ) {
                            withAnimation(.snappy(duration: 0.18)) { store.msgSlotFilter = sl.id }
                        }
                    }
                }
                .padding(.horizontal, 20)
                .padding(.vertical, 10)
            }
            .background(.ultraThinMaterial)

            Divider()

            if store.filteredMessages.isEmpty {
                VStack(spacing: 10) {
                    Image(systemName: "tray")
                        .font(.system(size: 36, weight: .light))
                        .foregroundStyle(.secondary)
                    Text("暂无短信")
                        .font(.headline)
                    Text("收到新短信时将实时推送到此处，并自动提取验证码。")
                        .font(.caption)
                        .foregroundStyle(.secondary)
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            } else {
                ScrollView {
                    LazyVStack(spacing: 10) {
                        ForEach(store.filteredMessages) { msg in
                            MessageRow(msg: msg) { otp in
                                store.copyToClipboard(otp, label: "已复制验证码")
                                Task { await store.markMessageRead(msg) }
                            }
                            .padding(14)
                            .glassCard(cornerRadius: 14, highlighted: !msg.isRead && msg.direction == "in")
                            .contentShape(Rectangle())
                            .onTapGesture {
                                if !msg.isRead && msg.direction == "in" {
                                    Task { await store.markMessageRead(msg) }
                                }
                            }
                        }
                    }
                    .padding(20)
                }
            }
        }
        .navigationTitle("短信中心")
        .searchable(text: $store.msgSearch, prompt: "搜索号码、正文、验证码")
        .toolbar {
            ToolbarItemGroup(placement: .primaryAction) {
                Button {
                    Task { await store.markRead(slotId: store.msgSlotFilter) }
                } label: {
                    Label("全部已读", systemImage: "envelope.open")
                }
                Button {
                    showComposer = true
                } label: {
                    Label("发送短信", systemImage: "square.and.pencil")
                }
                .disabled(store.slots.isEmpty)
            }
        }
        .sheet(isPresented: $showComposer) {
            ComposeSMSSheet(initialSlotId: store.msgSlotFilter == "all" ? (store.slots.first?.id ?? "") : store.msgSlotFilter)
                .environmentObject(store)
        }
    }
}

private struct FilterChip: View {
    let title: String
    let badge: Int
    let selected: Bool
    let action: () -> Void

    var body: some View {
        Button(action: action) {
            HStack(spacing: 5) {
                Text(title)
                    .font(.caption.weight(.medium))
                if badge > 0 {
                    Text("\(badge)")
                        .font(.caption2.weight(.bold))
                        .padding(.horizontal, 5)
                        .padding(.vertical, 1)
                        .background(selected ? Color.white.opacity(0.25) : Color.red.opacity(0.18), in: Capsule())
                        .foregroundStyle(selected ? .white : .red)
                }
            }
            .padding(.horizontal, 12)
            .padding(.vertical, 5)
            .background {
                if selected {
                    Capsule().fill(Color.accentColor)
                } else {
                    Capsule().fill(.thinMaterial)
                }
            }
            .foregroundStyle(selected ? .white : .primary)
            .overlay(
                Capsule().strokeBorder(selected ? Color.clear : Color.white.opacity(0.28), lineWidth: 0.7)
            )
        }
        .buttonStyle(.plain)
    }
}

private struct MessageRow: View {
    let msg: SMSMessage
    let onCopyOTP: (String) -> Void

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack(spacing: 8) {
                if !msg.isRead && msg.direction == "in" {
                    Circle()
                        .fill(Color.accentColor)
                        .frame(width: 8, height: 8)
                        .help("未读，点击短信即标为已读")
                }
                Image(systemName: msg.direction == "out" ? "arrow.up.right.circle.fill" : (msg.channel == "vowifi" ? "wifi.circle.fill" : "arrow.down.left.circle.fill"))
                    .foregroundStyle(msg.direction == "out" ? .secondary : (msg.channel == "vowifi" ? .cyan : Color.accentColor))
                    .font(.system(size: 16))

                Text(msg.peer)
                    .font(.system(.subheadline, design: .monospaced).weight(.semibold))

                Text(msg.slotAlias.isEmpty ? msg.slotId : msg.slotAlias)
                    .font(.caption2.weight(.medium))
                    .padding(.horizontal, 6)
                    .padding(.vertical, 2)
                    .background(.quaternary, in: RoundedRectangle(cornerRadius: 5, style: .continuous))

                Text(msg.channel.uppercased())
                    .font(.caption2.weight(.semibold))
                    .padding(.horizontal, 5)
                    .padding(.vertical, 2)
                    .background((msg.channel == "vowifi" ? Color.cyan : Color.green).opacity(0.14), in: RoundedRectangle(cornerRadius: 4, style: .continuous))
                    .foregroundStyle(msg.channel == "vowifi" ? .cyan : .green)

                Spacer()

                if msg.forwardStatus == "sent" {
                    Label("已转发", systemImage: "checkmark.circle.fill")
                        .font(.caption2)
                        .foregroundStyle(.green)
                } else if msg.forwardStatus == "failed" {
                    Label("转发失败", systemImage: "exclamationmark.circle.fill")
                        .font(.caption2)
                        .foregroundStyle(.red)
                }

                Text(msg.formattedTime)
                    .font(.system(.caption, design: .monospaced))
                    .foregroundStyle(.secondary)
            }

            HStack(alignment: .center, spacing: 12) {
                Text(msg.content)
                    .font(.body)
                    .textSelection(.enabled)
                    .frame(maxWidth: .infinity, alignment: .leading)

                if let otp = msg.otpCode, !otp.isEmpty {
                    Button {
                        onCopyOTP(otp)
                    } label: {
                        HStack(spacing: 5) {
                            Image(systemName: "doc.on.doc")
                                .font(.caption)
                            Text(otp)
                                .font(.system(.subheadline, design: .monospaced).weight(.bold))
                        }
                        .padding(.horizontal, 10)
                        .padding(.vertical, 5)
                    }
                    .buttonStyle(.borderedProminent)
                    .controlSize(.small)
                    .help("点击一键复制验证码")
                }
            }
            .padding(.leading, 24)
        }
    }
}

private struct ComposeSMSSheet: View {
    @EnvironmentObject var store: AppStore
    @Environment(\.dismiss) var dismiss

    @State var slotId: String
    @State private var recipient = ""
    @State private var content = ""
    @State private var sending = false

    init(initialSlotId: String) {
        _slotId = State(initialValue: initialSlotId)
    }

    var body: some View {
        VStack(spacing: 0) {
            Form {
                Picker("发信卡槽", selection: $slotId) {
                    ForEach(store.slots) { s in
                        Text("\(s.displayName) (\(s.port))").tag(s.id)
                    }
                }
                TextField("收件人号码", text: $recipient)
                Section("短信正文") {
                    TextEditor(text: $content)
                        .frame(height: 110)
                        .font(.body)
                }
            }
            .formStyle(.grouped)

            Divider()
            HStack {
                Spacer()
                Button("取消") { dismiss() }
                    .keyboardShortcut(.cancelAction)
                Button(sending ? "发送中..." : "立即发送") {
                    sending = true
                    Task {
                        let ok = await store.sendSMS(slotId: slotId, recipient: recipient, content: content)
                        sending = false
                        if ok { dismiss() }
                    }
                }
                .keyboardShortcut(.defaultAction)
                .buttonStyle(.borderedProminent)
                .disabled(sending || recipient.trimmingCharacters(in: .whitespaces).isEmpty || content.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
            }
            .padding(14)
        }
        .frame(width: 440, height: 340)
    }
}
