import React, { useEffect, useRef, useState } from 'react';
import { CornerDownLeft, Terminal, Trash2 } from 'lucide-react';
import type { Slot } from '../types';
import { api } from '../api';

export interface ConsoleLine {
  id: number;
  slotId: string;
  dir: 'tx' | 'rx' | 'err';
  text: string;
  time: string;
}

interface Props {
  slots: Slot[];
  selectedSlotId: string;
  onSelectSlot: (id: string) => void;
  lines: ConsoleLine[];
  onAppendLine: (line: Omit<ConsoleLine, 'id' | 'time'>) => void;
  onClear: () => void;
}

const QUICK_CMDS = [
  'AT',
  'ATI',
  'AT+CPIN?',
  'AT+CSQ',
  'AT+COPS?',
  'AT+CEREG?',
  'AT+CAVIMS?',
  'AT+CIREG?',
  'AT+CSIM=?',
  'AT#MSMS_INFO',
];

export const ConsoleView: React.FC<Props> = ({
  slots,
  selectedSlotId,
  onSelectSlot,
  lines,
  onAppendLine,
  onClear,
}) => {
  const [cmd, setCmd] = useState('');
  const [busy, setBusy] = useState(false);
  const bottomRef = useRef<HTMLDivElement>(null);

  const activeSlotId = selectedSlotId && slots.some((s) => s.id === selectedSlotId)
    ? selectedSlotId
    : slots[0]?.id || '';

  useEffect(() => {
    bottomRef.current?.scrollIntoView({ behavior: 'smooth' });
  }, [lines.length]);

  const runCmd = async (c: string) => {
    const trimmed = c.trim();
    if (!trimmed || !activeSlotId) return;
    setBusy(true);
    onAppendLine({ slotId: activeSlotId, dir: 'tx', text: trimmed });
    try {
      const res = await api.execAT(activeSlotId, trimmed);
      onAppendLine({ slotId: activeSlotId, dir: 'rx', text: res.response || '(empty)' });
    } catch (e: any) {
      onAppendLine({ slotId: activeSlotId, dir: 'err', text: e.message });
    } finally {
      setBusy(false);
    }
  };

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    if (!cmd.trim()) return;
    const toRun = cmd;
    setCmd('');
    runCmd(toRun);
  };

  const filtered = lines.filter((l) => !activeSlotId || l.slotId === activeSlotId);

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-xl font-semibold text-slate-900 tracking-tight">AT 诊断终端</h1>
          <p className="text-sm text-slate-500 mt-0.5">
            直发 3GPP AT 指令与 APDU 探测，排查 VoLTE / IMS / SIM 鉴权通道
          </p>
        </div>

        <div className="flex items-center gap-2">
          <select
            value={activeSlotId}
            onChange={(e) => onSelectSlot(e.target.value)}
            className="px-3 py-1.5 rounded-lg bg-white border border-slate-200 text-xs font-medium text-slate-700"
          >
            {slots.length === 0 && <option value="">无可用卡槽</option>}
            {slots.map((s) => (
              <option key={s.id} value={s.id}>
                {s.alias} ({s.port})
              </option>
            ))}
          </select>
          <button
            onClick={onClear}
            className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg text-xs text-slate-600 bg-white border border-slate-200 hover:bg-slate-50 cursor-pointer"
          >
            <Trash2 className="w-3.5 h-3.5" />
            清空
          </button>
        </div>
      </div>

      {/* Quick command pills */}
      <div className="flex flex-wrap gap-1.5">
        {QUICK_CMDS.map((q) => (
          <button
            key={q}
            disabled={busy || !activeSlotId}
            onClick={() => runCmd(q)}
            className="px-2.5 py-1 rounded-lg bg-white border border-slate-200 hover:border-indigo-300 hover:text-indigo-700 font-mono text-xs text-slate-700 transition disabled:opacity-50 cursor-pointer"
          >
            {q}
          </button>
        ))}
      </div>

      {/* Terminal Screen */}
      <div className="bg-slate-950 rounded-2xl border border-slate-800 overflow-hidden shadow-lg">
        <div className="px-4 py-2.5 bg-slate-900 border-b border-slate-800 flex items-center gap-2 text-xs text-slate-400">
          <Terminal className="w-3.5 h-3.5 text-emerald-400" />
          <span className="font-mono">
            {slots.find((s) => s.id === activeSlotId)?.port || 'No device selected'} · 115200 8N1
          </span>
        </div>

        <div className="p-4 h-80 overflow-y-auto font-mono text-xs space-y-2">
          {filtered.length === 0 ? (
            <div className="text-slate-500">点击上方快捷指令或输入任意 AT 命令开始调试...</div>
          ) : (
            filtered.map((l) => (
              <div key={l.id} className="leading-relaxed">
                <span className="text-slate-600 mr-2">[{l.time}]</span>
                {l.dir === 'tx' ? (
                  <span className="text-sky-400 font-semibold">&gt; {l.text}</span>
                ) : l.dir === 'err' ? (
                  <span className="text-rose-400">ERR: {l.text}</span>
                ) : (
                  <pre className="inline whitespace-pre-wrap text-emerald-300">{l.text}</pre>
                )}
              </div>
            ))
          )}
          <div ref={bottomRef} />
        </div>

        <form onSubmit={handleSubmit} className="p-3 bg-slate-900/90 border-t border-slate-800 flex gap-2">
          <input
            value={cmd}
            onChange={(e) => setCmd(e.target.value)}
            disabled={busy || !activeSlotId}
            placeholder="输入 AT 指令，例如 AT+CGSN 或 AT+CSIM=14,&quot;00A40004023F00&quot;..."
            className="flex-1 bg-slate-950 border border-slate-700 rounded-lg px-3 py-2 text-xs font-mono text-slate-100 placeholder:text-slate-600 focus:outline-none focus:border-indigo-500"
          />
          <button
            type="submit"
            disabled={busy || !activeSlotId}
            className="inline-flex items-center gap-1.5 px-4 py-2 rounded-lg bg-indigo-600 hover:bg-indigo-500 text-white text-xs font-medium disabled:opacity-50 cursor-pointer"
          >
            发送
            <CornerDownLeft className="w-3.5 h-3.5" />
          </button>
        </form>
      </div>
    </div>
  );
};
