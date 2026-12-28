export interface VoWiFiConfig {
  enabled: boolean;
  carrier_preset: string;
  epdg_host: string;
  proxy_url: string;
  auto_radio_switch?: boolean;
  cellular_fallback?: boolean;
  retry_count?: number;
  ims_state: string;
  last_error?: string;
}

export interface ReportConfig {
  daily_enabled: boolean;
  daily_time: string;
  notify_device_online: boolean;
  notify_device_offline: boolean;
  notify_vowifi_alert: boolean;
  last_daily_report_date?: string;
}

export interface Slot {
  id: string;
  iccid: string;
  imsi: string;
  phone_number: string;
  alias: string;
  note?: string;
  port: string;
  model: string;
  firmware: string;
  bridge_info: string;
  operator: string;
  mcc_mnc: string;
  signal_csq: number;
  signal_percent: number;
  network_type: string;
  volte_enabled: boolean;
  ims_registered: boolean;
  mode: '4g' | 'vowifi' | 'dual';
  status: 'online' | 'no_sim' | 'connecting' | 'offline' | 'virtual';
  virtual: boolean;
  vowifi: VoWiFiConfig;
  unread_count: number;
  last_seen: string;
  created_at: string;
}

export interface Message {
  id: number;
  slot_id: string;
  slot_alias: string;
  direction: 'in' | 'out';
  peer: string;
  content: string;
  otp_code?: string;
  channel: string;
  encoding: string;
  timestamp: string;
  forward_status: 'none' | 'sent' | 'failed' | 'partial';
  is_read: boolean;
}

export interface Forwarder {
  id: string;
  name: string;
  type: 'telegram' | 'feishu' | 'wecom' | 'dingtalk' | 'bark' | 'webhook';
  enabled: boolean;
  slot_ids: string[];
  keyword_filter: string;
  config: Record<string, string>;
  created_at?: string;
}

export interface ForwardLog {
  id: number;
  message_id: number;
  forwarder_id: string;
  forwarder_name: string;
  status: 'ok' | 'error';
  error?: string;
  timestamp: string;
}

export interface CarrierPreset {
  id: string;
  name: string;
  country: string;
  mcc: string;
  mnc: string;
  epdg_host: string;
  notes: string;
}

export interface ProbeResult {
  epdg_host: string;
  resolved_ips: string[];
  proxy_valid: boolean;
  proxy_note: string;
  ready: boolean;
  error?: string;
}

export interface SIMIdentity {
  iccid: string;
  imsi: string;
  mcc: string;
  mnc: string;
  mnc_length: number;
  usim_aid: string;
  isim_aid: string;
  impi: string;
  impu: string;
  domain: string;
  epdg_host: string;
}

export interface PCSCStatus {
  available: boolean;
  readers: { name: string; card_present: boolean }[];
  error?: string;
}

export interface WSEvent {
  type: 'slot_update' | 'slot_deleted' | 'message_new' | 'message_update' | 'forward_log' | 'at_log';
  payload: any;
  timestamp: string;
}
