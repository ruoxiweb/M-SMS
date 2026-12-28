import type { CarrierPreset, ForwardLog, Forwarder, Message, PCSCStatus, ProbeResult, ReportConfig, SIMIdentity, Slot } from './types';

async function req<T>(url: string, init?: RequestInit): Promise<T> {
  const res = await fetch(url, {
    headers: { 'Content-Type': 'application/json', ...(init?.headers || {}) },
    ...init,
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) {
    throw new Error(data.error || `HTTP ${res.status}`);
  }
  return data as T;
}

export const api = {
  listSlots: () => req<Slot[]>('/api/slots'),
  createVirtualSlot: (kind: '4g' | 'vowifi') =>
    req<Slot>('/api/slots/virtual', { method: 'POST', body: JSON.stringify({ kind }) }),
  updateSlot: (
    id: string,
    body: { alias: string; note: string; phone_number: string; mode: string; vowifi: Slot['vowifi'] }
  ) => req<Slot>(`/api/slots/${encodeURIComponent(id)}`, { method: 'PATCH', body: JSON.stringify(body) }),
  deleteSlot: (id: string) =>
    req<{ status: string }>(`/api/slots/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  resetSlot: (id: string) =>
    req<{ response: string }>(`/api/slots/${encodeURIComponent(id)}/reset`, { method: 'POST' }),
  execAT: (id: string, command: string) =>
    req<{ command: string; response: string }>(`/api/slots/${encodeURIComponent(id)}/at`, {
      method: 'POST',
      body: JSON.stringify({ command }),
    }),
  sendSMS: (id: string, recipient: string, content: string) =>
    req<Message>(`/api/slots/${encodeURIComponent(id)}/send`, {
      method: 'POST',
      body: JSON.stringify({ recipient, content }),
    }),
  simulateSMS: (id: string, sender?: string, content?: string) =>
    req<Message>(`/api/slots/${encodeURIComponent(id)}/simulate`, {
      method: 'POST',
      body: JSON.stringify({ sender: sender || '', content: content || '' }),
    }),
  probeVoWiFi: (id: string, epdg_host: string, proxy_url: string) =>
    req<ProbeResult>(`/api/slots/${encodeURIComponent(id)}/vowifi/probe`, {
      method: 'POST',
      body: JSON.stringify({ epdg_host, proxy_url }),
    }),
  connectVoWiFi: (id: string) =>
    req<{ status: string }>(`/api/slots/${encodeURIComponent(id)}/vowifi/connect`, { method: 'POST' }),
  disconnectVoWiFi: (id: string) =>
    req<{ status: string }>(`/api/slots/${encodeURIComponent(id)}/vowifi/disconnect`, { method: 'POST' }),
  readSIMIdentity: (id: string) =>
    req<SIMIdentity>(`/api/slots/${encodeURIComponent(id)}/sim-info`),
  listPCSCReaders: () => req<PCSCStatus>('/api/pcsc/readers'),

  listMessages: (slotId = 'all', q = '') => {
    const p = new URLSearchParams();
    if (slotId && slotId !== 'all') p.set('slot_id', slotId);
    if (q.trim()) p.set('q', q.trim());
    return req<Message[]>(`/api/messages?${p.toString()}`);
  },
  markRead: (slotId = 'all') =>
    req<{ status: string }>('/api/messages/read', {
      method: 'POST',
      body: JSON.stringify({ slot_id: slotId }),
    }),
  markMessageRead: (messageId: number) =>
    req<{ status: string }>(`/api/messages/${messageId}/read`, { method: 'POST' }),

  listForwarders: () => req<Forwarder[]>('/api/forwarders'),
  saveForwarder: (fw: Forwarder) =>
    req<Forwarder>('/api/forwarders', { method: 'POST', body: JSON.stringify(fw) }),
  deleteForwarder: (id: string) =>
    req<{ status: string }>(`/api/forwarders/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  testForwarder: (id: string) =>
    req<{ status: string }>(`/api/forwarders/${encodeURIComponent(id)}/test`, { method: 'POST' }),
  listForwardLogs: () => req<ForwardLog[]>('/api/forward-logs'),
  listVoWiFiPresets: () => req<CarrierPreset[]>('/api/vowifi/presets'),
  getReportConfig: () => req<ReportConfig>('/api/settings/reports'),
  saveReportConfig: (cfg: ReportConfig) =>
    req<ReportConfig>('/api/settings/reports', { method: 'PUT', body: JSON.stringify(cfg) }),
  sendDailyReport: () => req<{ status: string; channels: number }>('/api/reports/daily/send', { method: 'POST' }),
};
