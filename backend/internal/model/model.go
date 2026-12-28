package model

import "time"

type VoWiFiConfig struct {
	Enabled          bool   `json:"enabled"`
	CarrierPreset    string `json:"carrier_preset"`
	EPDGHost         string `json:"epdg_host"`
	ProxyURL         string `json:"proxy_url"`         // e.g. socks5://127.0.0.1:7890
	AutoRadioSwitch  bool   `json:"auto_radio_switch"` // VoWiFi 正常时自动关闭蜂窝(AT+CFUN=4)，异常重试3次失败后恢复蜂窝漫游(禁数据)
	CellularFallback bool   `json:"cellular_fallback,omitempty"`
	RetryCount       int    `json:"retry_count,omitempty"`
	IMSState         string `json:"ims_state"` // idle | authenticating | tunnel_up | registered | error
	LastError        string `json:"last_error,omitempty"`
}

type ReportConfig struct {
	DailyEnabled        bool   `json:"daily_enabled"`
	DailyTime           string `json:"daily_time"` // "HH:MM", default "09:00"
	NotifyDeviceOnline  bool   `json:"notify_device_online"`
	NotifyDeviceOffline bool   `json:"notify_device_offline"`
	NotifyVoWiFiAlert   bool   `json:"notify_vowifi_alert"`
	LastDailyReportDate string `json:"last_daily_report_date,omitempty"`
}

type Slot struct {
	ID            string       `json:"id"`             // ICCID if available, else port-derived or virtual ID
	ICCID         string       `json:"iccid"`
	IMSI          string       `json:"imsi"`
	PhoneNumber   string       `json:"phone_number"`
	Alias         string       `json:"alias"` // 短名称 / 简称（如：主号联通、美卡Ultra）
	Note          string       `json:"note"`  // SIM 卡详细备注（如：8元保号、美区Apple ID）
	Port          string       `json:"port"`
	Model         string       `json:"model"`
	Firmware      string       `json:"firmware"`
	BridgeInfo    string       `json:"bridge_info"`    // populated when AT#MSMS_INFO succeeds
	Operator      string       `json:"operator"`
	MCCMNC        string       `json:"mcc_mnc"`
	SignalCSQ     int          `json:"signal_csq"`     // 0-31, 99=unknown
	SignalPercent int          `json:"signal_percent"` // 0-100
	NetworkType   string       `json:"network_type"`   // 4G LTE / VoWiFi / Searching / Offline
	VoLTEEnabled  bool         `json:"volte_enabled"`
	IMSRegistered bool         `json:"ims_registered"`
	Mode          string       `json:"mode"`           // 4g | vowifi | dual
	Status        string       `json:"status"`         // online | no_sim | connecting | offline | virtual
	Virtual       bool         `json:"virtual"`
	VoWiFi        VoWiFiConfig `json:"vowifi"`
	UnreadCount   int          `json:"unread_count"`
	LastSeen      time.Time    `json:"last_seen"`
	CreatedAt     time.Time    `json:"created_at"`
}

type Message struct {
	ID            int64     `json:"id"`
	SlotID        string    `json:"slot_id"`
	SlotAlias     string    `json:"slot_alias"`
	Direction     string    `json:"direction"` // in | out
	Peer          string    `json:"peer"`      // sender for in, recipient for out
	Content       string    `json:"content"`
	OTPCode       string    `json:"otp_code,omitempty"`
	Channel       string    `json:"channel"` // 4g | vowifi | virtual
	Encoding      string    `json:"encoding"`
	Timestamp     time.Time `json:"timestamp"`
	ForwardStatus string    `json:"forward_status"` // none | sent | failed | partial
	IsRead        bool      `json:"is_read"`
}

type Forwarder struct {
	ID            string            `json:"id"`
	Name          string            `json:"name"`
	Type          string            `json:"type"` // telegram | feishu | wecom | dingtalk | bark | webhook
	Enabled       bool              `json:"enabled"`
	SlotIDs       []string          `json:"slot_ids"`       // empty = all slots
	KeywordFilter string            `json:"keyword_filter"` // comma-separated optional keywords
	Config        map[string]string `json:"config"`
	CreatedAt     time.Time         `json:"created_at"`
}

type ForwardLog struct {
	ID            int64     `json:"id"`
	MessageID     int64     `json:"message_id"`
	ForwarderID   string    `json:"forwarder_id"`
	ForwarderName string    `json:"forwarder_name"`
	Status        string    `json:"status"` // ok | error
	Error         string    `json:"error,omitempty"`
	Timestamp     time.Time `json:"timestamp"`
}

type Event struct {
	Type      string    `json:"type"` // slot_update | message_new | forward_log | at_log
	Payload   any       `json:"payload"`
	Timestamp time.Time `json:"timestamp"`
}
