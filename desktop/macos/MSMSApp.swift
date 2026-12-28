import AppKit
import SwiftUI
import UserNotifications

final class NativeAppDelegate: NSObject, NSApplicationDelegate, UNUserNotificationCenterDelegate {
    weak var store: AppStore?

    func applicationDidFinishLaunching(_ notification: Notification) {
        UNUserNotificationCenter.current().delegate = self
    }

    func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool {
        // Keep running in Menu Bar when main window is closed
        return false
    }

    func applicationWillTerminate(_ notification: Notification) {
        Task { @MainActor in
            store?.shutdown()
        }
    }

    func userNotificationCenter(
        _ center: UNUserNotificationCenter,
        willPresent notification: UNNotification,
        withCompletionHandler completionHandler: @escaping (UNNotificationPresentationOptions) -> Void
    ) {
        completionHandler([.banner, .sound, .badge])
    }

    func userNotificationCenter(
        _ center: UNUserNotificationCenter,
        didReceive response: UNNotificationResponse,
        withCompletionHandler completionHandler: @escaping () -> Void
    ) {
        if response.actionIdentifier == "COPY_OTP",
           let otp = response.notification.request.content.userInfo["otp"] as? String {
            NSPasteboard.general.clearContents()
            NSPasteboard.general.setString(otp, forType: .string)
        }
        completionHandler()
    }
}

@main
struct MSMSApp: App {
    @NSApplicationDelegateAdaptor(NativeAppDelegate.self) var appDelegate
    @StateObject private var store = AppStore()

    var body: some Scene {
        WindowGroup("M-SMS", id: "main") {
            MainRootView()
                .environmentObject(store)
                .frame(minWidth: 900, minHeight: 580)
                .onAppear {
                    appDelegate.store = store
                    if !store.backendReady {
                        store.bootstrap()
                    }
                }
        }
        .defaultSize(width: 1120, height: 720)
        .windowStyle(.hiddenTitleBar)
        .windowToolbarStyle(.unified(showsTitle: true))

        // Native macOS Menu Bar Popover (shows live slots + latest SMS + 1-click Copy OTP)
        MenuBarExtra {
            MenuBarPopoverView()
                .environmentObject(store)
        } label: {
            HStack(spacing: 4) {
                Image(systemName: "antenna.radiowaves.left.and.right")
                if store.onlineCount > 0 {
                    Text("\(store.onlineCount)")
                }
            }
        }
        .menuBarExtraStyle(.window)
    }
}

struct MainRootView: View {
    @EnvironmentObject var store: AppStore

    var body: some View {
        NavigationSplitView {
            List(SidebarTab.allCases, selection: $store.selectedTab) { tab in
                HStack {
                    Label(tab.title, systemImage: tab.icon)
                    Spacer()
                    if tab == .devices && !store.slots.isEmpty {
                        Text("\(store.slots.count)")
                            .font(.caption2.weight(.semibold))
                            .foregroundStyle(.secondary)
                    } else if tab == .messages && store.totalUnread > 0 {
                        Text("\(store.totalUnread)")
                            .font(.caption2.weight(.bold))
                            .padding(.horizontal, 6)
                            .padding(.vertical, 1)
                            .background(Color.red, in: Capsule())
                            .foregroundStyle(.white)
                    }
                }
                .tag(tab)
            }
            .listStyle(.sidebar)
            .navigationSplitViewColumnWidth(min: 200, ideal: 220, max: 255)
            .safeAreaInset(edge: .top, spacing: 6) {
                HStack(spacing: 10) {
                    Image(nsImage: NSApp.applicationIconImage)
                        .resizable()
                        .interpolation(.high)
                        .frame(width: 34, height: 34)
                        .clipShape(RoundedRectangle(cornerRadius: 8, style: .continuous))
                        .shadow(color: .black.opacity(0.14), radius: 3, y: 1.5)

                    VStack(alignment: .leading, spacing: 1) {
                        Text("M-SMS")
                            .font(.system(size: 15, weight: .bold, design: .rounded))
                            .foregroundStyle(.primary)
                        Text("4G & VoWiFi Gateway")
                            .font(.caption2)
                            .foregroundStyle(.secondary)
                    }
                    Spacer()
                }
                .padding(.horizontal, 14)
                .padding(.top, 8)
                .padding(.bottom, 6)
            }
            .safeAreaInset(edge: .bottom) {
                VStack(alignment: .leading, spacing: 6) {
                    HStack {
                        Circle()
                            .fill(store.wsConnected ? Color.green : Color.orange)
                            .frame(width: 7, height: 7)
                        Text(store.wsConnected ? "实时服务运行中" : "正在重连...")
                            .font(.caption2)
                            .foregroundStyle(.secondary)
                        Spacer()
                        Text("v0.3")
                            .font(.caption2.monospaced())
                            .foregroundStyle(.tertiary)
                    }
                    HStack {
                        Text("在线卡槽")
                            .foregroundStyle(.secondary)
                        Spacer()
                        Text("\(store.onlineCount) / \(store.slots.count)")
                            .fontWeight(.medium)
                    }
                    .font(.caption2)

                    if store.vowifiCount > 0 {
                        HStack {
                            Text("VoWiFi 已注册")
                                .foregroundStyle(.secondary)
                            Spacer()
                            Text("\(store.vowifiRegisteredCount) / \(store.vowifiCount)")
                                .fontWeight(.medium)
                                .foregroundStyle(store.vowifiRegisteredCount > 0 ? .green : .secondary)
                        }
                        .font(.caption2)
                    }

                    HStack {
                        Text("PC/SC 读卡器")
                            .foregroundStyle(.secondary)
                        Spacer()
                        Text(store.pcsc.available ? "就绪 (\(store.pcsc.readers?.count ?? 0))" : "未启用")
                            .foregroundStyle(store.pcsc.available ? .green : .secondary)
                    }
                    .font(.caption2)
                }
                .padding(11)
                .background(.thinMaterial, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
                .overlay(
                    RoundedRectangle(cornerRadius: 12, style: .continuous)
                        .strokeBorder(Color.white.opacity(0.22), lineWidth: 0.7)
                )
                .padding(.horizontal, 12)
                .padding(.bottom, 12)
            }
        } detail: {
            ZStack(alignment: .bottomTrailing) {
                VisualEffectBackdrop(material: .underWindowBackground, blendingMode: .behindWindow)
                    .ignoresSafeArea()

                Group {
                    switch store.selectedTab {
                    case .devices:
                        DevicesView()
                    case .messages:
                        MessagesView()
                    case .forwarders:
                        ForwardersView()
                    case .console:
                        ConsoleView()
                    }
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)

                if let toast = store.toastText {
                    HStack(spacing: 6) {
                        Image(systemName: store.toastIsError ? "exclamationmark.triangle.fill" : "checkmark.circle.fill")
                            .foregroundStyle(store.toastIsError ? .red : .green)
                        Text(toast)
                    }
                    .font(.caption.weight(.medium))
                    .padding(.horizontal, 14)
                    .padding(.vertical, 9)
                    .background(.ultraThickMaterial, in: Capsule())
                    .overlay(Capsule().strokeBorder(Color.white.opacity(0.3), lineWidth: 0.8))
                    .shadow(color: .black.opacity(0.16), radius: 12, y: 5)
                    .padding(20)
                    .transition(.move(edge: .bottom).combined(with: .opacity))
                }
            }
            .animation(.snappy(duration: 0.22), value: store.toastText)
        }
    }
}

struct MenuBarPopoverView: View {
    @EnvironmentObject var store: AppStore
    @Environment(\.openWindow) private var openWindow

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            // Header
            HStack {
                Label("M-SMS", systemImage: "antenna.radiowaves.left.and.right")
                    .font(.headline)
                Spacer()
                Text("\(store.onlineCount) 在线")
                    .font(.caption.weight(.medium))
                    .padding(.horizontal, 7)
                    .padding(.vertical, 2)
                    .background(Color.green.opacity(0.16), in: Capsule())
                    .foregroundStyle(.green)
            }

            Divider()

            // Latest 3 incoming SMS right inside the Menu Bar!
            VStack(alignment: .leading, spacing: 8) {
                Text("最近短信")
                    .font(.caption.weight(.semibold))
                    .foregroundStyle(.secondary)

                let recent = store.messages.filter { $0.direction == "in" }.prefix(3)
                if recent.isEmpty {
                    Text("暂无新短信")
                        .font(.caption)
                        .foregroundStyle(.tertiary)
                        .frame(maxWidth: .infinity, alignment: .center)
                        .padding(.vertical, 8)
                } else {
                    ForEach(Array(recent)) { sms in
                        VStack(alignment: .leading, spacing: 4) {
                            HStack {
                                Text(sms.peer)
                                    .font(.caption.monospaced().weight(.semibold))
                                Spacer()
                                Text(sms.formattedTime)
                                    .font(.caption2.monospaced())
                                    .foregroundStyle(.secondary)
                            }
                            Text(sms.content)
                                .font(.caption)
                                .lineLimit(2)
                                .foregroundStyle(.secondary)
                            if let otp = sms.otpCode, !otp.isEmpty {
                                Button {
                                    store.copyToClipboard(otp, label: "已复制验证码")
                                    Task { await store.markMessageRead(sms) }
                                } label: {
                                    Label("复制验证码 \(otp)", systemImage: "doc.on.doc")
                                        .font(.caption2.weight(.semibold))
                                }
                                .buttonStyle(.borderedProminent)
                                .controlSize(.mini)
                            }
                        }
                        .padding(9)
                        .background(.regularMaterial, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                        .overlay(
                            RoundedRectangle(cornerRadius: 10, style: .continuous)
                                .strokeBorder(Color.white.opacity(0.22), lineWidth: 0.6)
                        )
                        .contentShape(Rectangle())
                        .onTapGesture {
                            if !sms.isRead {
                                Task { await store.markMessageRead(sms) }
                            }
                        }
                    }
                }
            }

            Divider()

            // Quick Actions
            VStack(spacing: 4) {
                Button {
                    NSApp.activate(ignoringOtherApps: true)
                    openWindow(id: "main")
                } label: {
                    Label("打开 M-SMS 主窗口", systemImage: "macwindow")
                        .frame(maxWidth: .infinity, alignment: .leading)
                }
                .buttonStyle(.borderless)

                Button {
                    Task { await store.sendDailyReportNow() }
                } label: {
                    Label("立即推送在网状态报告", systemImage: "chart.bar.doc.horizontal")
                        .frame(maxWidth: .infinity, alignment: .leading)
                }
                .buttonStyle(.borderless)

                Button {
                    store.openWebUIInBrowser()
                } label: {
                    Label("在浏览器中打开 Web 版", systemImage: "safari")
                        .frame(maxWidth: .infinity, alignment: .leading)
                }
                .buttonStyle(.borderless)

                Button {
                    store.toggleLaunchAtLogin()
                } label: {
                    HStack {
                        Label("开机自动启动", systemImage: "power")
                        Spacer()
                        if store.launchAtLogin {
                            Image(systemName: "checkmark")
                                .foregroundStyle(Color.accentColor)
                        }
                    }
                    .frame(maxWidth: .infinity, alignment: .leading)
                }
                .buttonStyle(.borderless)

                Button {
                    store.openDataFolder()
                } label: {
                    Label("打开数据与日志目录", systemImage: "folder")
                        .frame(maxWidth: .infinity, alignment: .leading)
                }
                .buttonStyle(.borderless)

                Divider()
                    .padding(.vertical, 2)

                Button(role: .destructive) {
                    store.shutdown()
                    NSApp.terminate(nil)
                } label: {
                    Label("退出 M-SMS", systemImage: "xmark.circle")
                        .frame(maxWidth: .infinity, alignment: .leading)
                }
                .buttonStyle(.borderless)
            }
            .font(.subheadline)
        }
        .padding(14)
        .frame(width: 315)
        .background(.ultraThinMaterial)
    }
}
