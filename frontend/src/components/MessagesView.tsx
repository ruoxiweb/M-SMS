import React, { useState } from 'react';
import {
  Check,
  Copy,
  MailCheck,
  Search,
  Send,
  Sparkles,
  Wifi,
  Radio,
  ArrowUpRight,
  ArrowDownLeft,
} from 'lucide-react';
import type { Message, Slot } from '../types';
import { api } from '../api';

interface Props {
  slots: Slot[];
  messages: Message[];
  selectedSlotId: string;
  onSelectSlot: (id: string) => void;
  search: string;
  onSearch: (q: string) => void;
  onReload: () => void;
  notify: (msg: string, kind?: 'ok' | 'err') => void;
}

export const MessagesView: React.FC<Props> = ({
  slots,
  messages,
  selectedSlotId,
  onSelectSlot,
  search,
  onSearch,
  onReload,
  notify,
}) => {
  const [copiedId, setCopiedId] = useState<number | null>(null);
  const [composerOpen, setComposerOpen] = useState(false);
  const [sendSlotId, setSendSlotId] = useState(slots[0]?.id || '');
  const [recipient, setRecipient] = useState('');
  const [content, setContent] = useState('');
  const [sending, setSending] = useState(false);

  const handleCopyOTP = async (msg: Message) => {
    if (!msg.otp_code) return;
    try {
      await navigator.clipboard.writeText(msg.otp_code);
      setCopiedId(msg.id);
      notify(`已复制验证码 ${msg.otp_code}`);
      if (!msg.is_read && msg.direction === 'in') {
        api.markMessageRead(msg.id).then(onReload).catch(() => {});
      }
      setTimeout(() => setCopiedId(null), 2000);
    } catch {
      notify('复制失败，请手动选中复制', 'err');
    }
  };

  const handleClickMessage = (msg: Message) => {
    if (!msg.is_read && msg.direction === 'in') {
      api.markMessageRead(msg.id).then(onReload).catch(() => {});
    }
  };

  const handleMarkAllRead = async () => {
    try {
      await api.markRead(selectedSlotId);
      onReload();
      notify('已全部标为已读');
    } catch (e: any) {
      notify(e.message, 'err');
    }
  };

  const handleSend = async (e: React.FormEvent) => {
    e.preventDefault();
    const targetSlot = sendSlotId || slots[0]?.id;
    if (!targetSlot) {
      notify('没有可用卡槽', 'err');
      return;
    }
    setSending(true);
    try {
      await api.sendSMS(targetSlot, recipient, content);
      notify('短信已发送');
      setContent('');
      setComposerOpen(false);
      onReload();
    } catch (err: any) {
      notify(err.message, 'err');
    } finally {
      setSending(false);
    }
  };

  return (
    <div className="space-y-5">
      {/* Header */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-xl font-semibold text-slate-900 tracking-tight">短信中心</h1>
          <p className="text-sm text-slate-500 mt-0.5">
            支持中文 UCS2 与长短信自动拼接 · 自动提取验证码一键复制
          </p>
        </div>
        <div className="flex items-center gap-2">
          <button
            onClick={handleMarkAllRead}
            className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg text-xs font-medium bg-white border border-slate-200 text-slate-700 hover:bg-slate-50 transition cursor-pointer"
          >
            <MailCheck className="w-3.5 h-3.5" />
            全部已读
          </button>
          <button
            onClick={() => {
              setSendSlotId(selectedSlotId !== 'all' ? selectedSlotId : slots[0]?.id || '');
              setComposerOpen((v) => !v);
            }}
            className="inline-flex items-center gap-1.5 px-3.5 py-1.5 rounded-lg text-xs font-medium bg-indigo-600 text-white hover:bg-indigo-700 shadow-xs transition cursor-pointer"
          >
            <Send className="w-3.5 h-3.5" />
            发送短信
          </button>
        </div>
      </div>

      {/* Inline Send SMS Composer */}
      {composerOpen && (
        <form
          onSubmit={handleSend}
          className="bg-white rounded-2xl border border-indigo-200 p-4 shadow-sm space-y-3"
        >
          <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
            <div>
              <label className="block text-xs font-medium text-slate-600 mb-1">发信卡槽</label>
              <select
                value={sendSlotId}
                onChange={(e) => setSendSlotId(e.target.value)}
                className="w-full px-3 py-2 rounded-lg border border-slate-200 text-sm bg-white"
              >
                {slots.map((s) => (
                  <option key={s.id} value={s.id}>
                    {s.alias} ({s.operator || s.port})
                  </option>
                ))}
              </select>
            </div>
            <div>
              <label className="block text-xs font-medium text-slate-600 mb-1">收件人号码</label>
              <input
                required
                value={recipient}
                onChange={(e) => setRecipient(e.target.value)}
                placeholder="例如：13800138000 或 +14155550199"
                className="w-full px-3 py-2 rounded-lg border border-slate-200 text-sm focus:outline-none focus:ring-2 focus:ring-indigo-500/30"
              />
            </div>
          </div>
          <div>
            <textarea
              required
              rows={2}
              value={content}
              onChange={(e) => setContent(e.target.value)}
              placeholder="输入短信内容（支持中文）..."
              className="w-full px-3 py-2 rounded-lg border border-slate-200 text-sm focus:outline-none focus:ring-2 focus:ring-indigo-500/30"
            />
          </div>
          <div className="flex justify-end gap-2">
            <button
              type="button"
              onClick={() => setComposerOpen(false)}
              className="px-3 py-1.5 rounded-lg text-xs font-medium text-slate-600 hover:bg-slate-100 cursor-pointer"
            >
              取消
            </button>
            <button
              type="submit"
              disabled={sending}
              className="px-4 py-1.5 rounded-lg text-xs font-medium bg-indigo-600 text-white hover:bg-indigo-700 disabled:opacity-50 cursor-pointer"
            >
              {sending ? '发送中...' : '立即发送'}
            </button>
          </div>
        </form>
      )}

      {/* Filter pills + search */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex flex-wrap items-center gap-1.5">
          <button
            onClick={() => onSelectSlot('all')}
            className={`px-3 py-1.5 rounded-full text-xs font-medium transition cursor-pointer ${
              selectedSlotId === 'all'
                ? 'bg-slate-900 text-white shadow-xs'
                : 'bg-white border border-slate-200 text-slate-600 hover:bg-slate-50'
            }`}
          >
            全部卡槽
          </button>
          {slots.map((sl) => (
            <button
              key={sl.id}
              onClick={() => onSelectSlot(sl.id)}
              className={`inline-flex items-center gap-1.5 px-3 py-1.5 rounded-full text-xs font-medium transition cursor-pointer ${
                selectedSlotId === sl.id
                  ? 'bg-indigo-600 text-white shadow-xs'
                  : 'bg-white border border-slate-200 text-slate-600 hover:bg-slate-50'
              }`}
            >
              <span>{sl.alias || sl.id}</span>
              {sl.unread_count > 0 && (
                <span
                  className={`px-1.5 rounded-full text-[10px] ${
                    selectedSlotId === sl.id ? 'bg-white/20 text-white' : 'bg-rose-100 text-rose-600'
                  }`}
                >
                  {sl.unread_count}
                </span>
              )}
            </button>
          ))}
        </div>

        <div className="relative w-full sm:w-64">
          <Search className="w-4 h-4 text-slate-400 absolute left-3 top-1/2 -translate-y-1/2" />
          <input
            value={search}
            onChange={(e) => onSearch(e.target.value)}
            placeholder="搜索号码、正文、验证码..."
            className="w-full pl-9 pr-3 py-1.5 rounded-lg bg-white border border-slate-200 text-xs focus:outline-none focus:ring-2 focus:ring-indigo-500/30"
          />
        </div>
      </div>

      {/* Messages List */}
      {messages.length === 0 ? (
        <div className="bg-white rounded-2xl border border-slate-200 p-12 text-center text-sm text-slate-500">
          暂无短信记录。给已插卡的模组发一条短信，或在「卡槽与设备」页点注入测试短信按钮。
        </div>
      ) : (
        <div className="space-y-2.5">
          {messages.map((m) => (
            <div
              key={m.id}
              onClick={() => handleClickMessage(m)}
              className={`bg-white rounded-2xl border p-4 transition-all ${
                !m.is_read && m.direction === 'in'
                  ? 'border-indigo-300 shadow-xs cursor-pointer hover:bg-indigo-50/20'
                  : 'border-slate-200/80 hover:border-slate-300'
              }`}
            >
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex items-center gap-2 min-w-0">
                  {!m.is_read && m.direction === 'in' && (
                    <span className="w-2 h-2 rounded-full bg-indigo-500 shrink-0" title="未读，点击标为已读" />
                  )}
                  <span
                    className={`w-6 h-6 rounded-lg flex items-center justify-center shrink-0 ${
                      m.direction === 'out'
                        ? 'bg-slate-100 text-slate-600'
                        : m.channel === 'vowifi'
                        ? 'bg-sky-50 text-sky-600'
                        : 'bg-indigo-50 text-indigo-600'
                    }`}
                  >
                    {m.direction === 'out' ? (
                      <ArrowUpRight className="w-3.5 h-3.5" />
                    ) : (
                      <ArrowDownLeft className="w-3.5 h-3.5" />
                    )}
                  </span>
                  <span className="font-semibold text-sm text-slate-900 font-mono">{m.peer}</span>
                  <span className="px-2 py-0.5 rounded-md text-[11px] font-medium bg-slate-100 text-slate-600">
                    {m.slot_alias || m.slot_id}
                  </span>
                  <span
                    className={`inline-flex items-center gap-1 px-1.5 py-0.5 rounded text-[10px] font-medium ${
                      m.channel === 'vowifi'
                        ? 'bg-sky-50 text-sky-700'
                        : 'bg-emerald-50 text-emerald-700'
                    }`}
                  >
                    {m.channel === 'vowifi' ? <Wifi className="w-2.5 h-2.5" /> : <Radio className="w-2.5 h-2.5" />}
                    {m.channel.toUpperCase()}
                  </span>
                </div>

                <div className="flex items-center gap-2 text-xs text-slate-400">
                  {m.forward_status === 'sent' && (
                    <span className="px-2 py-0.5 rounded-full text-[10px] bg-emerald-50 text-emerald-700 font-medium">
                      已转发
                    </span>
                  )}
                  {m.forward_status === 'failed' && (
                    <span className="px-2 py-0.5 rounded-full text-[10px] bg-rose-50 text-rose-600 font-medium">
                      转发失败
                    </span>
                  )}
                  <span className="font-mono">{new Date(m.timestamp).toLocaleString('zh-CN')}</span>
                </div>
              </div>

              <div className="mt-2.5 flex flex-wrap items-center justify-between gap-3 pl-8">
                <p className="text-sm text-slate-700 leading-relaxed whitespace-pre-wrap break-all flex-1">
                  {m.content}
                </p>

                {m.otp_code && (
                  <button
                    onClick={() => handleCopyOTP(m)}
                    className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl bg-indigo-50 hover:bg-indigo-100 border border-indigo-200/70 text-indigo-700 text-xs font-semibold font-mono shrink-0 transition cursor-pointer"
                  >
                    <Sparkles className="w-3.5 h-3.5" />
                    {m.otp_code}
                    {copiedId === m.id ? (
                      <Check className="w-3.5 h-3.5 text-emerald-600" />
                    ) : (
                      <Copy className="w-3.5 h-3.5 opacity-70" />
                    )}
                  </button>
                )}
              </div>
            </div>
          ))}
        </div>
      )}
    </div>
  );
};
