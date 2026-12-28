import React, { useEffect, useState } from 'react';
import {
  BellRing,
  CheckCircle2,
  Plus,
  Send,
  Trash2,
  XCircle,
  X,
} from 'lucide-react';
import type { ForwardLog, Forwarder, ReportConfig, Slot } from '../types';
import { api } from '../api';

interface Props {
  slots: Slot[];
  forwarders: Forwarder[];
  logs: ForwardLog[];
  onReload: () => void;
  notify: (msg: string, kind?: 'ok' | 'err') => void;
}

const CHANNEL_TYPES = [
  {
    id: 'telegram',
    label: 'Telegram Bot',
    fields: [
      { key: 'bot_token', label: 'Bot Token', placeholder: '123456:ABC-DEF...' },
      { key: 'chat_id', label: 'Chat ID', placeholder: '你的用户 ID 或群组 ID' },
      { key: 'api_base', label: '自定义 API 反代（可选）', placeholder: 'https://api.telegram.org' },
    ],
  },
  {
    id: 'feishu',
    label: '飞书机器人',
    fields: [
      { key: 'webhook_url', label: 'Webhook URL', placeholder: 'https://open.feishu.cn/open-apis/bot/v2/hook/...' },
      { key: 'secret', label: '签名密钥（可选）', placeholder: '如启用签名校验请填写' },
    ],
  },
  {
    id: 'wecom',
    label: '企业微信机器人',
    fields: [
      { key: 'webhook_url', label: 'Webhook URL', placeholder: 'https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=...' },
    ],
  },
  {
    id: 'dingtalk',
    label: '钉钉机器人',
    fields: [
      { key: 'webhook_url', label: 'Webhook URL', placeholder: 'https://oapi.dingtalk.com/robot/send?access_token=...' },
      { key: 'secret', label: '加签 Secret（可选）', placeholder: 'SEC...' },
    ],
  },
  {
    id: 'bark',
    label: 'Bark (iOS 推送)',
    fields: [
      { key: 'device_key', label: 'Device Key', placeholder: '你的 Bark Key' },
      { key: 'server_url', label: '服务器地址（可选）', placeholder: 'https://api.day.app' },
    ],
  },
  {
    id: 'webhook',
    label: '自定义 Webhook',
    fields: [
      { key: 'url', label: 'POST URL', placeholder: 'https://example.com/sms-hook' },
      { key: 'auth_header', label: 'Authorization Header（可选）', placeholder: 'Bearer xxx' },
    ],
  },
] as const;

export const ForwardersView: React.FC<Props> = ({ slots, forwarders, logs, onReload, notify }) => {
  const [modalOpen, setModalOpen] = useState(false);
  const [draft, setDraft] = useState<Forwarder>({
    id: '',
    name: '',
    type: 'telegram',
    enabled: true,
    slot_ids: [],
    keyword_filter: '',
    config: {},
  });
  const [testingId, setTestingId] = useState<string | null>(null);
  const [reportCfg, setReportCfg] = useState<ReportConfig>({
    daily_enabled: false,
    daily_time: '09:00',
    notify_device_online: true,
    notify_device_offline: true,
    notify_vowifi_alert: true,
  });
  const [sendingReport, setSendingReport] = useState(false);

  useEffect(() => {
    api.getReportConfig().then(setReportCfg).catch(() => {});
  }, []);

  const updateReportCfg = async (next: ReportConfig) => {
    setReportCfg(next);
    try {
      const saved = await api.saveReportConfig(next);
      setReportCfg(saved);
      notify('状态报告设置已保存');
    } catch (err: any) {
      notify(err.message, 'err');
    }
  };

  const handleSendReportNow = async () => {
    setSendingReport(true);
    try {
      const res = await api.sendDailyReport();
      if (res.channels === 0) {
        notify('未发送：请先启用至少一个转发渠道', 'err');
      } else {
        notify(`在网状态报告已推送到 ${res.channels} 个渠道`);
      }
      onReload();
    } catch (err: any) {
      notify(`发送失败：${err.message}`, 'err');
    } finally {
      setSendingReport(false);
    }
  };

  const openNew = () => {
    setDraft({
      id: '',
      name: '',
      type: 'telegram',
      enabled: true,
      slot_ids: [],
      keyword_filter: '',
      config: {},
    });
    setModalOpen(true);
  };

  const openEdit = (fw: Forwarder) => {
    setDraft({ ...fw, slot_ids: [...(fw.slot_ids || [])], config: { ...(fw.config || {}) } });
    setModalOpen(true);
  };

  const handleSave = async (e: React.FormEvent) => {
    e.preventDefault();
    try {
      await api.saveForwarder(draft);
      notify('转发渠道已保存');
      setModalOpen(false);
      onReload();
    } catch (err: any) {
      notify(err.message, 'err');
    }
  };

  const handleToggle = async (fw: Forwarder) => {
    try {
      await api.saveForwarder({ ...fw, enabled: !fw.enabled });
      onReload();
    } catch (err: any) {
      notify(err.message, 'err');
    }
  };

  const handleDelete = async (id: string) => {
    try {
      await api.deleteForwarder(id);
      notify('已删除转发渠道');
      onReload();
    } catch (err: any) {
      notify(err.message, 'err');
    }
  };

  const handleTest = async (fw: Forwarder) => {
    setTestingId(fw.id);
    try {
      await api.testForwarder(fw.id);
      notify(`测试消息已发送到「${fw.name}」`);
    } catch (err: any) {
      notify(`发送失败：${err.message}`, 'err');
    } finally {
      setTestingId(null);
    }
  };

  const typeMeta = CHANNEL_TYPES.find((t) => t.id === draft.type) || CHANNEL_TYPES[0];

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-xl font-semibold text-slate-900 tracking-tight">转发渠道</h1>
          <p className="text-sm text-slate-500 mt-0.5">
            支持按卡槽和关键词精细路由，自动将收到的短信与验证码推送到指定渠道
          </p>
        </div>
        <button
          onClick={openNew}
          className="inline-flex items-center gap-1.5 px-3.5 py-2 rounded-lg text-xs font-medium bg-indigo-600 text-white hover:bg-indigo-700 shadow-xs transition cursor-pointer"
        >
          <Plus className="w-4 h-4" />
          新增转发渠道
        </button>
      </div>

      {/* Status Reports & Device Online/Offline Alerts */}
      <div className="bg-white rounded-2xl border border-slate-200 p-5 shadow-xs space-y-4">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div>
            <h2 className="text-sm font-semibold text-slate-900">状态报告与设备上下线通知</h2>
            <p className="text-xs text-slate-500 mt-0.5">
              通过下方已启用的转发渠道，定时推送每日在网状态、设备连接/离线及 VoWiFi 异常兜底告警
            </p>
          </div>
          <button
            onClick={handleSendReportNow}
            disabled={sendingReport}
            className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg text-xs font-medium bg-indigo-50 text-indigo-700 hover:bg-indigo-100 transition cursor-pointer"
          >
            <Send className="w-3.5 h-3.5" />
            {sendingReport ? '发送中...' : '立即发送状态报告'}
          </button>
        </div>

        <div className="pt-3 border-t border-slate-100 flex flex-wrap items-center justify-between gap-4">
          <label className="inline-flex items-center gap-2 text-xs font-medium text-slate-700 cursor-pointer">
            <input
              type="checkbox"
              checked={reportCfg.daily_enabled}
              onChange={(e) => updateReportCfg({ ...reportCfg, daily_enabled: e.target.checked })}
              className="rounded border-slate-300 text-indigo-600 focus:ring-indigo-500"
            />
            定时每日在网状态报告
          </label>
          <div className="flex items-center gap-2">
            <span className="text-xs text-slate-500">每天推送时间</span>
            <input
              type="time"
              value={reportCfg.daily_time}
              onChange={(e) => setReportCfg({ ...reportCfg, daily_time: e.target.value })}
              onBlur={() => updateReportCfg(reportCfg)}
              className="px-2.5 py-1 rounded-lg border border-slate-200 font-mono text-xs"
            />
          </div>
        </div>

        <div className="flex flex-wrap items-center gap-6 text-xs text-slate-700">
          <label className="inline-flex items-center gap-2 cursor-pointer">
            <input
              type="checkbox"
              checked={reportCfg.notify_device_online}
              onChange={(e) => updateReportCfg({ ...reportCfg, notify_device_online: e.target.checked })}
              className="rounded border-slate-300 text-indigo-600 focus:ring-indigo-500"
            />
            设备已连接报告
          </label>
          <label className="inline-flex items-center gap-2 cursor-pointer">
            <input
              type="checkbox"
              checked={reportCfg.notify_device_offline}
              onChange={(e) => updateReportCfg({ ...reportCfg, notify_device_offline: e.target.checked })}
              className="rounded border-slate-300 text-indigo-600 focus:ring-indigo-500"
            />
            设备已离线报告
          </label>
          <label className="inline-flex items-center gap-2 cursor-pointer">
            <input
              type="checkbox"
              checked={reportCfg.notify_vowifi_alert}
              onChange={(e) => updateReportCfg({ ...reportCfg, notify_vowifi_alert: e.target.checked })}
              className="rounded border-slate-300 text-indigo-600 focus:ring-indigo-500"
            />
            VoWiFi 异常兜底告警
          </label>
        </div>
      </div>

      {/* Forwarders Grid */}
      {forwarders.length === 0 ? (
        <div className="bg-white border border-dashed border-slate-300 rounded-2xl p-10 text-center">
          <BellRing className="w-8 h-8 text-slate-300 mx-auto mb-3" />
          <p className="text-sm font-medium text-slate-700">尚未配置任何转发渠道</p>
          <p className="text-xs text-slate-500 mt-1">
            支持 Telegram、飞书、企业微信、钉钉、Bark (iOS) 与自定义 Webhook
          </p>
        </div>
      ) : (
        <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
          {forwarders.map((fw) => (
            <div
              key={fw.id}
              className="bg-white rounded-2xl border border-slate-200 p-4 shadow-xs flex flex-col justify-between"
            >
              <div className="flex items-start justify-between gap-3">
                <div>
                  <div className="flex items-center gap-2">
                    <h3 className="font-semibold text-sm text-slate-900">{fw.name}</h3>
                    <span className="px-2 py-0.5 rounded-md text-[10px] font-semibold uppercase bg-indigo-50 text-indigo-700">
                      {fw.type}
                    </span>
                  </div>
                  <p className="text-xs text-slate-500 mt-1">
                    作用范围：
                    {fw.slot_ids?.length
                      ? fw.slot_ids
                          .map((id) => slots.find((s) => s.id === id)?.alias || id)
                          .join(', ')
                      : '全部卡槽'}
                    {fw.keyword_filter ? ` · 关键词: ${fw.keyword_filter}` : ''}
                  </p>
                </div>

                <button
                  onClick={() => handleToggle(fw)}
                  className={`w-10 h-5.5 rounded-full transition-colors p-0.5 cursor-pointer ${
                    fw.enabled ? 'bg-emerald-500' : 'bg-slate-200'
                  }`}
                  title={fw.enabled ? '点击禁用' : '点击启用'}
                >
                  <span
                    className={`block w-4.5 h-4.5 rounded-full bg-white shadow-xs transition-transform ${
                      fw.enabled ? 'translate-x-4.5' : 'translate-x-0'
                    }`}
                  />
                </button>
              </div>

              <div className="mt-4 pt-3 border-t border-slate-100 flex items-center justify-between">
                <div className="flex items-center gap-2">
                  <button
                    onClick={() => handleTest(fw)}
                    disabled={testingId === fw.id}
                    className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg text-xs font-medium bg-indigo-50 text-indigo-700 hover:bg-indigo-100 transition cursor-pointer"
                  >
                    <Send className="w-3 h-3" />
                    {testingId === fw.id ? '发送中...' : '发送测试'}
                  </button>
                  <button
                    onClick={() => openEdit(fw)}
                    className="px-2.5 py-1.5 rounded-lg text-xs font-medium bg-slate-100 text-slate-700 hover:bg-slate-200/70 transition cursor-pointer"
                  >
                    编辑
                  </button>
                </div>
                <button
                  onClick={() => handleDelete(fw.id)}
                  className="p-1.5 rounded-lg text-slate-400 hover:text-rose-600 hover:bg-rose-50 transition cursor-pointer"
                >
                  <Trash2 className="w-4 h-4" />
                </button>
              </div>
            </div>
          ))}
        </div>
      )}

      {/* Recent Forwarding Logs */}
      <div className="bg-white rounded-2xl border border-slate-200 overflow-hidden">
        <div className="px-5 py-3.5 border-b border-slate-100 flex items-center justify-between">
          <h2 className="text-sm font-semibold text-slate-800">最近投递日志</h2>
          <span className="text-xs text-slate-400">{logs.length} 条记录</span>
        </div>
        {logs.length === 0 ? (
          <div className="p-6 text-center text-xs text-slate-400">暂无投递记录</div>
        ) : (
          <div className="divide-y divide-slate-100 max-h-64 overflow-y-auto">
            {logs.map((l) => (
              <div key={l.id} className="px-5 py-2.5 flex items-center justify-between gap-3 text-xs">
                <div className="flex items-center gap-2 min-w-0">
                  {l.status === 'ok' ? (
                    <CheckCircle2 className="w-4 h-4 text-emerald-500 shrink-0" />
                  ) : (
                    <XCircle className="w-4 h-4 text-rose-500 shrink-0" />
                  )}
                  <span className="font-medium text-slate-800">{l.forwarder_name}</span>
                  <span className="text-slate-400">SMS #{l.message_id}</span>
                  {l.error && <span className="text-rose-600 truncate">{l.error}</span>}
                </div>
                <span className="text-slate-400 font-mono shrink-0">
                  {new Date(l.timestamp).toLocaleTimeString('zh-CN')}
                </span>
              </div>
            ))}
          </div>
        )}
      </div>

      {/* Add/Edit Forwarder Modal */}
      {modalOpen && (
        <div className="fixed inset-0 z-50 bg-slate-900/40 backdrop-blur-xs flex items-center justify-center p-4">
          <form
            onSubmit={handleSave}
            className="bg-white rounded-2xl shadow-xl border border-slate-200 w-full max-w-lg overflow-hidden"
          >
            <div className="px-6 py-4 border-b border-slate-100 flex items-center justify-between">
              <h2 className="text-base font-semibold text-slate-900">
                {draft.id ? '编辑转发渠道' : '新增转发渠道'}
              </h2>
              <button
                type="button"
                onClick={() => setModalOpen(false)}
                className="p-1.5 rounded-lg text-slate-400 hover:bg-slate-100 cursor-pointer"
              >
                <X className="w-4 h-4" />
              </button>
            </div>

            <div className="p-6 space-y-4 max-h-[75vh] overflow-y-auto">
              <div className="grid grid-cols-2 gap-3">
                <div>
                  <label className="block text-xs font-medium text-slate-600 mb-1">渠道名称</label>
                  <input
                    required
                    value={draft.name}
                    onChange={(e) => setDraft({ ...draft, name: e.target.value })}
                    placeholder="如：我的 Telegram 通知"
                    className="w-full px-3 py-2 rounded-lg border border-slate-200 text-sm"
                  />
                </div>
                <div>
                  <label className="block text-xs font-medium text-slate-600 mb-1">渠道类型</label>
                  <select
                    value={draft.type}
                    onChange={(e) => setDraft({ ...draft, type: e.target.value as any, config: {} })}
                    className="w-full px-3 py-2 rounded-lg border border-slate-200 text-sm bg-white"
                  >
                    {CHANNEL_TYPES.map((t) => (
                      <option key={t.id} value={t.id}>
                        {t.label}
                      </option>
                    ))}
                  </select>
                </div>
              </div>

              {typeMeta.fields.map((f) => (
                <div key={f.key}>
                  <label className="block text-xs font-medium text-slate-600 mb-1">{f.label}</label>
                  <input
                    value={draft.config[f.key] || ''}
                    onChange={(e) =>
                      setDraft({
                        ...draft,
                        config: { ...draft.config, [f.key]: e.target.value },
                      })
                    }
                    placeholder={f.placeholder}
                    className="w-full px-3 py-2 rounded-lg border border-slate-200 text-xs font-mono"
                  />
                </div>
              ))}

              <div>
                <label className="block text-xs font-medium text-slate-600 mb-1.5">
                  绑定卡槽（不选则转发全部卡槽）
                </label>
                <div className="flex flex-wrap gap-1.5">
                  {slots.map((sl) => {
                    const active = draft.slot_ids.includes(sl.id);
                    return (
                      <button
                        key={sl.id}
                        type="button"
                        onClick={() => {
                          const next = active
                            ? draft.slot_ids.filter((id) => id !== sl.id)
                            : [...draft.slot_ids, sl.id];
                          setDraft({ ...draft, slot_ids: next });
                        }}
                        className={`px-2.5 py-1 rounded-lg text-xs border transition cursor-pointer ${
                          active
                            ? 'bg-indigo-50 border-indigo-400 text-indigo-700 font-medium'
                            : 'bg-white border-slate-200 text-slate-600'
                        }`}
                      >
                        {sl.alias || sl.id}
                      </button>
                    );
                  })}
                </div>
              </div>

              <div>
                <label className="block text-xs font-medium text-slate-600 mb-1">
                  关键词过滤（可选，英文逗号分隔，留空转发所有短信）
                </label>
                <input
                  value={draft.keyword_filter}
                  onChange={(e) => setDraft({ ...draft, keyword_filter: e.target.value })}
                  placeholder="验证码, code, OTP, 银行"
                  className="w-full px-3 py-2 rounded-lg border border-slate-200 text-xs"
                />
              </div>
            </div>

            <div className="px-6 py-3.5 bg-slate-50 border-t border-slate-100 flex justify-end gap-2">
              <button
                type="button"
                onClick={() => setModalOpen(false)}
                className="px-4 py-2 rounded-lg text-xs font-medium text-slate-600 hover:bg-slate-200/70 cursor-pointer"
              >
                取消
              </button>
              <button
                type="submit"
                className="px-4 py-2 rounded-lg text-xs font-medium bg-indigo-600 text-white hover:bg-indigo-700 cursor-pointer"
              >
                保存渠道
              </button>
            </div>
          </form>
        </div>
      )}
    </div>
  );
};
