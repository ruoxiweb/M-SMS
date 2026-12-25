import React, { useCallback, useEffect, useState } from 'react';
import {
  BellRing,
  Cpu,
  MessageSquare,
  Radio,
  Terminal,
  Wifi,
} from 'lucide-react';
import { api } from './api';
import type { CarrierPreset, ForwardLog, Forwarder, Message, PCSCStatus, Slot, WSEvent } from './types';
import { DevicesView } from './components/DevicesView';
import { MessagesView } from './components/MessagesView';
import { ForwardersView } from './components/ForwardersView';
import { ConsoleView, type ConsoleLine } from './components/ConsoleView';

type Tab = 'devices' | 'messages' | 'forwarders' | 'console';

export default function App() {
  const [tab, setTab] = useState<Tab>('devices');
  const [slots, setSlots] = useState<Slot[]>([]);
  const [messages, setMessages] = useState<Message[]>([]);
  const [forwarders, setForwarders] = useState<Forwarder[]>([]);
  const [forwardLogs, setForwardLogs] = useState<ForwardLog[]>([]);
  const [presets, setPresets] = useState<CarrierPreset[]>([]);
  const [pcsc, setPcsc] = useState<PCSCStatus>({ available: false, readers: [] });

  const [msgSlotFilter, setMsgSlotFilter] = useState<string>('all');
  const [msgSearch, setMsgSearch] = useState<string>('');
  const [consoleSlotId, setConsoleSlotId] = useState<string>('');
  const [consoleLines, setConsoleLines] = useState<ConsoleLine[]>([]);

  const [wsConnected, setWsConnected] = useState(false);
  const [toast, setToast] = useState<{ text: string; kind: 'ok' | 'err' } | null>(null);

  const notify = useCallback((text: string, kind: 'ok' | 'err' = 'ok') => {
    setToast({ text, kind });
    setTimeout(() => {
      setToast((cur) => (cur?.text === text ? null : cur));
    }, 3000);
  }, []);

  const loadSlots = useCallback(async () => {
    try {
      const data = await api.listSlots();
      setSlots(data);
    } catch {
      // ignore initial boot race
    }
  }, []);

  const loadMessages = useCallback(async () => {
    try {
      const data = await api.listMessages(msgSlotFilter, msgSearch);
      setMessages(data);
    } catch {
      // ignore
    }
  }, [msgSlotFilter, msgSearch]);

  const loadForwarding = useCallback(async () => {
    try {
      const [fws, logs] = await Promise.all([api.listForwarders(), api.listForwardLogs()]);
      setForwarders(fws);
      setForwardLogs(logs);
    } catch {
      // ignore
    }
  }, []);

  useEffect(() => {
    loadSlots();
    loadForwarding();
    api.listVoWiFiPresets().then(setPresets).catch(() => {});
    api.listPCSCReaders().then(setPcsc).catch(() => {});
  }, [loadSlots, loadForwarding]);

  useEffect(() => {
    loadMessages();
  }, [loadMessages]);

  // WebSocket real-time subscription with auto-reconnect
  useEffect(() => {
    let ws: WebSocket | null = null;
    let closed = false;
    let retryTimer: number | undefined;

    const connect = () => {
      if (closed) return;
      const proto = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
      ws = new WebSocket(`${proto}//${window.location.host}/ws`);
      ws.onopen = () => setWsConnected(true);
      ws.onclose = () => {
        setWsConnected(false);
        if (!closed) retryTimer = window.setTimeout(connect, 2500);
      };
      ws.onmessage = (ev) => {
        try {
          const event: WSEvent = JSON.parse(ev.data);
          if (event.type === 'slot_update' || event.type === 'slot_deleted') {
            loadSlots();
          } else if (event.type === 'message_new' || event.type === 'message_update') {
            loadMessages();
            loadSlots();
          } else if (event.type === 'forward_log') {
            loadForwarding();
          } else if (event.type === 'at_log' && event.payload?.line) {
            setConsoleLines((prev) => [
              ...prev.slice(-200),
              {
                id: Date.now() + Math.random(),
                slotId: event.payload.slot_id,
                dir: event.payload.dir === 'tx' ? 'tx' : 'rx',
                text: event.payload.line,
                time: new Date().toLocaleTimeString('zh-CN'),
              },
            ]);
          }
        } catch {
          // ignore malformed ws frame
        }
      };
    };

    connect();
    return () => {
      closed = true;
      if (retryTimer) clearTimeout(retryTimer);
      ws?.close();
    };
  }, [loadSlots, loadMessages, loadForwarding]);

  const totalUnread = slots.reduce((sum, s) => sum + (s.unread_count || 0), 0);
  const onlineCount = slots.filter((s) => s.status === 'online' || s.status === 'virtual').length;

  const navItems: { id: Tab; label: string; icon: React.ReactNode; badge?: number }[] = [
    { id: 'devices', label: '卡槽设备', icon: <Cpu className="w-4 h-4" />, badge: slots.length },
    { id: 'messages', label: '短信中心', icon: <MessageSquare className="w-4 h-4" />, badge: totalUnread || undefined },
    { id: 'forwarders', label: '转发渠道', icon: <BellRing className="w-4 h-4" /> },
    { id: 'console', label: 'AT 终端', icon: <Terminal className="w-4 h-4" /> },
  ];

  return (
    <div className="min-h-screen flex bg-slate-50 text-slate-900">
      {/* Sidebar */}
      <aside className="w-60 bg-white border-r border-slate-200/90 flex flex-col justify-between shrink-0 sticky top-0 h-screen">
        <div>
          {/* Brand */}
          <div className="px-5 py-5 flex items-center gap-3">
            <div className="w-9 h-9 rounded-xl bg-gradient-to-br from-indigo-600 to-sky-500 text-white flex items-center justify-center shadow-sm">
              <Radio className="w-5 h-5" />
            </div>
            <div>
              <div className="font-bold text-base tracking-tight text-slate-900 leading-none">M-SMS</div>
              <div className="text-[11px] text-slate-400 mt-1">4G & VoWiFi Gateway</div>
            </div>
          </div>

          {/* Nav */}
          <nav className="px-3 mt-2 space-y-1">
            {navItems.map((item) => {
              const active = tab === item.id;
              return (
                <button
                  key={item.id}
                  onClick={() => setTab(item.id)}
                  className={`w-full flex items-center justify-between px-3 py-2.5 rounded-xl text-sm font-medium transition cursor-pointer ${
                    active
                      ? 'bg-indigo-50 text-indigo-700'
                      : 'text-slate-600 hover:bg-slate-100/80 hover:text-slate-900'
                  }`}
                >
                  <span className="flex items-center gap-2.5">
                    {item.icon}
                    {item.label}
                  </span>
                  {item.badge !== undefined && item.badge > 0 && (
                    <span
                      className={`px-2 py-0.5 rounded-full text-[11px] font-semibold ${
                        item.id === 'messages'
                          ? 'bg-rose-500 text-white'
                          : active
                          ? 'bg-indigo-100 text-indigo-700'
                          : 'bg-slate-100 text-slate-600'
                      }`}
                    >
                      {item.badge}
                    </span>
                  )}
                </button>
              );
            })}
          </nav>
        </div>

        {/* Bottom Live Status */}
        <div className="p-4 border-t border-slate-100 space-y-2.5">
          <div className="rounded-xl bg-slate-50 border border-slate-200/70 p-3 space-y-1.5">
            <div className="flex items-center justify-between text-xs">
              <span className="text-slate-500">实时总线</span>
              <span
                className={`inline-flex items-center gap-1 font-medium ${
                  wsConnected ? 'text-emerald-600' : 'text-amber-600'
                }`}
              >
                <span className={`w-1.5 h-1.5 rounded-full ${wsConnected ? 'bg-emerald-500' : 'bg-amber-500'}`} />
                {wsConnected ? '已连接' : '重连中'}
              </span>
            </div>
            <div className="flex items-center justify-between text-xs">
              <span className="text-slate-500">在线卡槽</span>
              <span className="font-semibold text-slate-800">
                {onlineCount} / {slots.length}
              </span>
            </div>
            <div className="flex items-center justify-between text-xs">
              <span className="text-slate-500 flex items-center gap-1">
                <Wifi className="w-3 h-3 text-sky-500" />
                VoWiFi 槽位
              </span>
              <span className="font-semibold text-sky-700">
                {slots.filter((s) => s.mode === 'vowifi' || s.mode === 'dual').length}
              </span>
            </div>
            <div className="flex items-center justify-between text-xs">
              <span className="text-slate-500">PC/SC 读卡器</span>
              <span className={`font-medium ${pcsc.available ? 'text-emerald-600' : 'text-slate-400'}`}>
                {pcsc.available ? `就绪 (${pcsc.readers?.length || 0})` : '未启用'}
              </span>
            </div>
          </div>
          <div className="text-[11px] text-slate-400 text-center">M-SMS v0.2.0 · MIT Open Source</div>
        </div>
      </aside>

      {/* Main Content */}
      <main className="flex-1 min-w-0 p-6 lg:p-8 max-w-6xl">
        {tab === 'devices' && (
          <DevicesView
            slots={slots}
            presets={presets}
            onRefresh={loadSlots}
            onOpenMessages={(id) => {
              setMsgSlotFilter(id);
              setTab('messages');
            }}
            onOpenConsole={(id) => {
              setConsoleSlotId(id);
              setTab('console');
            }}
            notify={notify}
          />
        )}
        {tab === 'messages' && (
          <MessagesView
            slots={slots}
            messages={messages}
            selectedSlotId={msgSlotFilter}
            onSelectSlot={setMsgSlotFilter}
            search={msgSearch}
            onSearch={setMsgSearch}
            onReload={() => {
              loadMessages();
              loadSlots();
            }}
            notify={notify}
          />
        )}
        {tab === 'forwarders' && (
          <ForwardersView
            slots={slots}
            forwarders={forwarders}
            logs={forwardLogs}
            onReload={loadForwarding}
            notify={notify}
          />
        )}
        {tab === 'console' && (
          <ConsoleView
            slots={slots}
            selectedSlotId={consoleSlotId}
            onSelectSlot={setConsoleSlotId}
            lines={consoleLines}
            onAppendLine={(line) =>
              setConsoleLines((prev) => [
                ...prev.slice(-200),
                { ...line, id: Date.now() + Math.random(), time: new Date().toLocaleTimeString('zh-CN') },
              ])
            }
            onClear={() => setConsoleLines([])}
          />
        )}
      </main>

      {/* Floating Toast */}
      {toast && (
        <div
          className={`fixed bottom-5 right-5 z-50 px-4 py-2.5 rounded-xl shadow-lg text-xs font-medium text-white transition-all ${
            toast.kind === 'err' ? 'bg-rose-600' : 'bg-slate-900'
          }`}
        >
          {toast.text}
        </div>
      )}
    </div>
  );
}
