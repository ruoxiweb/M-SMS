import SwiftUI

struct ConsoleView: View {
    @EnvironmentObject var store: AppStore
    @State private var inputCmd = ""
    @State private var busy = false

    private let quickCommands = [
        "AT", "ATI", "AT+CPIN?", "AT+CSQ", "AT+COPS?",
        "AT+CEREG?", "AT+CAVIMS?", "AT+CIREG?", "AT+CSIM=?", "AT#MSMS_INFO"
    ]

    private var activeSlotId: String {
        if store.slots.contains(where: { $0.id == store.consoleSlotId }) {
            return store.consoleSlotId
        }
        return store.slots.first?.id ?? ""
    }

    private var filteredLines: [ConsoleLine] {
        store.consoleLines.filter { activeSlotId.isEmpty || $0.slotId == activeSlotId }
    }

    var body: some View {
        VStack(spacing: 12) {
            // Quick AT chips
            ScrollView(.horizontal, showsIndicators: false) {
                HStack(spacing: 6) {
                    ForEach(quickCommands, id: \.self) { cmd in
                        Button(cmd) {
                            run(cmd)
                        }
                        .buttonStyle(.bordered)
                        .controlSize(.small)
                        .font(.system(.caption, design: .monospaced))
                        .disabled(busy || activeSlotId.isEmpty)
                    }
                }
                .padding(.horizontal, 18)
                .padding(.top, 12)
            }

            // Native terminal output surface
            ScrollViewReader { proxy in
                ScrollView {
                    LazyVStack(alignment: .leading, spacing: 6) {
                        if filteredLines.isEmpty {
                            Text("点击上方快捷 AT 指令，或在下方输入自定义命令 / 查看实时 VoWiFi 握手日志...")
                                .font(.system(.caption, design: .monospaced))
                                .foregroundStyle(.gray)
                        } else {
                            ForEach(filteredLines) { line in
                                HStack(alignment: .top, spacing: 8) {
                                    Text("[\(line.time)]")
                                        .foregroundStyle(.gray)
                                    Text(line.dir == "tx" ? "> \(line.text)" : (line.dir == "err" ? "ERR: \(line.text)" : line.text))
                                        .foregroundStyle(line.dir == "tx" ? Color.cyan : (line.dir == "err" ? Color.red : Color.green))
                                        .textSelection(.enabled)
                                }
                                .font(.system(size: 12, design: .monospaced))
                                .id(line.id)
                            }
                        }
                    }
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(14)
                }
                .background(
                    ZStack {
                        RoundedRectangle(cornerRadius: 14, style: .continuous)
                            .fill(.ultraThinMaterial)
                        RoundedRectangle(cornerRadius: 14, style: .continuous)
                            .fill(Color(red: 0.05, green: 0.07, blue: 0.11).opacity(0.82))
                    }
                )
                .overlay(
                    RoundedRectangle(cornerRadius: 14, style: .continuous)
                        .strokeBorder(Color.white.opacity(0.18), lineWidth: 0.9)
                )
                .shadow(color: .black.opacity(0.12), radius: 12, y: 4)
                .padding(.horizontal, 18)
                .onChange(of: filteredLines.count) { _, _ in
                    if let last = filteredLines.last {
                        withAnimation { proxy.scrollTo(last.id, anchor: .bottom) }
                    }
                }
            }

            // Input bar
            HStack(spacing: 8) {
                TextField("输入 AT 指令，例如 AT+CGSN 或 AT+CSIM=14,\"00A40004023F00\"", text: $inputCmd)
                    .textFieldStyle(.roundedBorder)
                    .font(.system(.body, design: .monospaced))
                    .onSubmit { submit() }
                    .disabled(busy || activeSlotId.isEmpty)

                Button("发送") { submit() }
                    .buttonStyle(.borderedProminent)
                    .disabled(busy || activeSlotId.isEmpty || inputCmd.trimmingCharacters(in: .whitespaces).isEmpty)
            }
            .padding(.horizontal, 18)
            .padding(.bottom, 16)
        }
        .navigationTitle("AT 诊断终端")
        .toolbar {
            ToolbarItemGroup(placement: .primaryAction) {
                Picker("设备", selection: $store.consoleSlotId) {
                    if store.slots.isEmpty {
                        Text("无可用设备").tag("")
                    }
                    ForEach(store.slots) { s in
                        Text("\(s.displayName) (\(s.port))").tag(s.id)
                    }
                }
                .frame(width: 240)

                Button {
                    store.consoleLines.removeAll()
                } label: {
                    Label("清空", systemImage: "trash")
                }
            }
        }
    }

    private func submit() {
        let c = inputCmd
        inputCmd = ""
        run(c)
    }

    private func run(_ cmd: String) {
        guard !activeSlotId.isEmpty else { return }
        busy = true
        Task {
            await store.execAT(slotId: activeSlotId, command: cmd)
            busy = false
        }
    }
}
