import Foundation

struct VoWiFiConfig: Codable, Equatable, Hashable {
    var enabled: Bool
    var carrierPreset: String
    var epdgHost: String
    var proxyURL: String
    var autoRadioSwitch: Bool
    var cellularFallback: Bool
    var retryCount: Int
    var imsState: String
    var lastError: String?

    enum CodingKeys: String, CodingKey {
        case enabled
        case carrierPreset = "carrier_preset"
        case epdgHost = "epdg_host"
        case proxyURL = "proxy_url"
        case autoRadioSwitch = "auto_radio_switch"
        case cellularFallback = "cellular_fallback"
        case retryCount = "retry_count"
        case imsState = "ims_state"
        case lastError = "last_error"
    }

    init(
        enabled: Bool = false,
        carrierPreset: String = "",
        epdgHost: String = "",
        proxyURL: String = "",
        autoRadioSwitch: Bool = false,
        cellularFallback: Bool = false,
        retryCount: Int = 0,
        imsState: String = "idle",
        lastError: String? = nil
    ) {
        self.enabled = enabled
        self.carrierPreset = carrierPreset
        self.epdgHost = epdgHost
        self.proxyURL = proxyURL
        self.autoRadioSwitch = autoRadioSwitch
        self.cellularFallback = cellularFallback
        self.retryCount = retryCount
        self.imsState = imsState
        self.lastError = lastError
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        enabled = try c.decodeIfPresent(Bool.self, forKey: .enabled) ?? false
        carrierPreset = try c.decodeIfPresent(String.self, forKey: .carrierPreset) ?? ""
        epdgHost = try c.decodeIfPresent(String.self, forKey: .epdgHost) ?? ""
        proxyURL = try c.decodeIfPresent(String.self, forKey: .proxyURL) ?? ""
        autoRadioSwitch = try c.decodeIfPresent(Bool.self, forKey: .autoRadioSwitch) ?? false
        cellularFallback = try c.decodeIfPresent(Bool.self, forKey: .cellularFallback) ?? false
        retryCount = try c.decodeIfPresent(Int.self, forKey: .retryCount) ?? 0
        imsState = try c.decodeIfPresent(String.self, forKey: .imsState) ?? "idle"
        lastError = try c.decodeIfPresent(String.self, forKey: .lastError)
    }
}

struct ReportConfig: Codable, Equatable {
    var dailyEnabled: Bool
    var dailyTime: String
    var notifyDeviceOnline: Bool
    var notifyDeviceOffline: Bool
    var notifyVoWiFiAlert: Bool
    var lastDailyReportDate: String?

    enum CodingKeys: String, CodingKey {
        case dailyEnabled = "daily_enabled"
        case dailyTime = "daily_time"
        case notifyDeviceOnline = "notify_device_online"
        case notifyDeviceOffline = "notify_device_offline"
        case notifyVoWiFiAlert = "notify_vowifi_alert"
        case lastDailyReportDate = "last_daily_report_date"
    }

    init(
        dailyEnabled: Bool = false,
        dailyTime: String = "09:00",
        notifyDeviceOnline: Bool = true,
        notifyDeviceOffline: Bool = true,
        notifyVoWiFiAlert: Bool = true,
        lastDailyReportDate: String? = nil
    ) {
        self.dailyEnabled = dailyEnabled
        self.dailyTime = dailyTime
        self.notifyDeviceOnline = notifyDeviceOnline
        self.notifyDeviceOffline = notifyDeviceOffline
        self.notifyVoWiFiAlert = notifyVoWiFiAlert
        self.lastDailyReportDate = lastDailyReportDate
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        dailyEnabled = try c.decodeIfPresent(Bool.self, forKey: .dailyEnabled) ?? false
        dailyTime = try c.decodeIfPresent(String.self, forKey: .dailyTime) ?? "09:00"
        notifyDeviceOnline = try c.decodeIfPresent(Bool.self, forKey: .notifyDeviceOnline) ?? true
        notifyDeviceOffline = try c.decodeIfPresent(Bool.self, forKey: .notifyDeviceOffline) ?? true
        notifyVoWiFiAlert = try c.decodeIfPresent(Bool.self, forKey: .notifyVoWiFiAlert) ?? true
        lastDailyReportDate = try c.decodeIfPresent(String.self, forKey: .lastDailyReportDate)
    }
}

struct Slot: Codable, Identifiable, Equatable {
    let id: String
    var iccid: String
    var imsi: String
    var phoneNumber: String
    var alias: String
    var note: String?
    var port: String
    var model: String
    var firmware: String
    var bridgeInfo: String
    var `operator`: String
    var mccMnc: String
    var signalCsq: Int
    var signalPercent: Int
    var networkType: String
    var volteEnabled: Bool
    var imsRegistered: Bool
    var mode: String
    var status: String
    var virtual: Bool
    var vowifi: VoWiFiConfig
    var unreadCount: Int
    var lastSeen: String
    var createdAt: String

    enum CodingKeys: String, CodingKey {
        case id, iccid, imsi, alias, note, port, model, firmware, `operator`, mode, status, virtual, vowifi
        case phoneNumber = "phone_number"
        case bridgeInfo = "bridge_info"
        case mccMnc = "mcc_mnc"
        case signalCsq = "signal_csq"
        case signalPercent = "signal_percent"
        case networkType = "network_type"
        case volteEnabled = "volte_enabled"
        case imsRegistered = "ims_registered"
        case unreadCount = "unread_count"
        case lastSeen = "last_seen"
        case createdAt = "created_at"
    }

    var isOnline: Bool { status == "online" || status == "virtual" }
    var isVoWiFiMode: Bool { mode == "vowifi" || mode == "dual" }
    var displayName: String { alias.isEmpty ? id : alias }
    var noteText: String { (note ?? "").trimmingCharacters(in: .whitespacesAndNewlines) }
    var maskedICCID: String {
        guard iccid.count >= 10 else { return iccid.isEmpty ? "-" : iccid }
        return "\(iccid.prefix(6))••••\(iccid.suffix(4))"
    }
}

struct SMSMessage: Codable, Identifiable, Equatable {
    let id: Int64
    var slotId: String
    var slotAlias: String
    var direction: String
    var peer: String
    var content: String
    var otpCode: String?
    var channel: String
    var encoding: String
    var timestamp: String
    var forwardStatus: String
    var isRead: Bool

    enum CodingKeys: String, CodingKey {
        case id, direction, peer, content, channel, encoding, timestamp
        case slotId = "slot_id"
        case slotAlias = "slot_alias"
        case otpCode = "otp_code"
        case forwardStatus = "forward_status"
        case isRead = "is_read"
    }

    var formattedTime: String {
        let iso = ISO8601DateFormatter()
        iso.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        let date = iso.date(from: timestamp) ?? ISO8601DateFormatter().date(from: timestamp)
        guard let date else { return String(timestamp.prefix(19)).replacingOccurrences(of: "T", with: " ") }
        let df = DateFormatter()
        df.dateFormat = "MM-dd HH:mm:ss"
        return df.string(from: date)
    }
}

struct Forwarder: Codable, Identifiable, Equatable {
    var id: String
    var name: String
    var type: String
    var enabled: Bool
    var slotIds: [String]
    var keywordFilter: String
    var config: [String: String]
    var createdAt: String?

    enum CodingKeys: String, CodingKey {
        case id, name, type, enabled, config
        case slotIds = "slot_ids"
        case keywordFilter = "keyword_filter"
        case createdAt = "created_at"
    }
}

struct ForwardLog: Codable, Identifiable, Equatable {
    let id: Int64
    var messageId: Int64
    var forwarderId: String
    var forwarderName: String
    var status: String
    var error: String?
    var timestamp: String

    enum CodingKeys: String, CodingKey {
        case id, status, error, timestamp
        case messageId = "message_id"
        case forwarderId = "forwarder_id"
        case forwarderName = "forwarder_name"
    }

    var shortTime: String {
        let iso = ISO8601DateFormatter()
        iso.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        let date = iso.date(from: timestamp) ?? ISO8601DateFormatter().date(from: timestamp)
        guard let date else { return timestamp }
        let df = DateFormatter()
        df.dateFormat = "HH:mm:ss"
        return df.string(from: date)
    }
}

struct CarrierPreset: Codable, Identifiable, Hashable {
    let id: String
    let name: String
    let country: String
    let mcc: String
    let mnc: String
    let epdgHost: String
    let notes: String

    enum CodingKeys: String, CodingKey {
        case id, name, country, mcc, mnc, notes
        case epdgHost = "epdg_host"
    }
}

struct ProbeResult: Codable {
    let epdgHost: String
    let resolvedIPs: [String]?
    let proxyValid: Bool
    let proxyNote: String
    let ready: Bool
    let error: String?

    enum CodingKeys: String, CodingKey {
        case ready, error
        case epdgHost = "epdg_host"
        case resolvedIPs = "resolved_ips"
        case proxyValid = "proxy_valid"
        case proxyNote = "proxy_note"
    }
}

struct SIMIdentity: Codable {
    let iccid: String
    let imsi: String
    let mcc: String
    let mnc: String
    let mncLength: Int
    let usimAid: String
    let isimAid: String
    let impi: String
    let impu: String
    let domain: String
    let epdgHost: String

    enum CodingKeys: String, CodingKey {
        case iccid, imsi, mcc, mnc, impi, impu, domain
        case mncLength = "mnc_length"
        case usimAid = "usim_aid"
        case isimAid = "isim_aid"
        case epdgHost = "epdg_host"
    }
}

struct PCSCReader: Codable, Hashable {
    let name: String
    let cardPresent: Bool

    enum CodingKeys: String, CodingKey {
        case name
        case cardPresent = "card_present"
    }
}

struct PCSCStatus: Codable {
    let available: Bool
    let readers: [PCSCReader]?
    let error: String?
}

struct ConsoleLine: Identifiable {
    let id = UUID()
    let slotId: String
    let dir: String // tx | rx | err
    let text: String
    let time: String
}

enum SidebarTab: String, CaseIterable, Identifiable {
    case devices
    case messages
    case forwarders
    case console

    var id: String { rawValue }
    var title: String {
        switch self {
        case .devices: return "卡槽设备"
        case .messages: return "短信中心"
        case .forwarders: return "转发渠道"
        case .console: return "AT 诊断终端"
        }
    }
    var icon: String {
        switch self {
        case .devices: return "simcard.2"
        case .messages: return "message.badge.waveform"
        case .forwarders: return "paperplane"
        case .console: return "terminal"
        }
    }
}
