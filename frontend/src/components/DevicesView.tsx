import React, { useState } from 'react';
import {
  Cpu,
  Globe,
  MessageSquarePlus,
  Plus,
  Radio,
  RotateCw,
  Settings2,
  Signal,
  Trash2,
  Wifi,
  CheckCircle2,
  AlertCircle,
  X,
  ShieldCheck,
} from 'lucide-react';
import type { CarrierPreset, ProbeResult, SIMIdentity, Slot } from '../types';
import { api } from '../api';

interface Props {
  slots: Slot[];
  presets: CarrierPreset[];
  onRefresh: () => void;
  onOpenMessages: (slotId: string) => void;
  onOpenConsole: (slotId: string) => void;
  notify: (msg: string, kind?: 'ok' | 'err') => void;
}

function SignalBars({ percent, online }: { percent: number; online: boolean }) {
  const active = !online ? 0 : percent >= 75 ? 4 : percent >= 50 ? 3 : percent >= 25 ? 2 : percent > 0 ? 1 : 0;
  return (
    <div className="flex items-end gap-0.5 h-3.5" title={`信号 ${percent}%`}>
      {[1, 2, 3, 4].map((bar) => (
        <span
          key={bar}
          style={{ height: `${bar * 25}%` }}
          className={`w-1 rounded-full transition-colors ${
            bar <= active ? 'bg-emerald-500' : 'bg-slate-200'
          }`}
        />
      ))}
    </div>
  );
}

export const DevicesView: React.FC<Props> = ({
  slots,
  presets,
  onRefresh,
  onOpenMessages,
  onOpenConsole,
  notify,
}) => {
  const [editing, setEditing] = useState<Slot | null>(null);
  const [alias, setAlias] = useState('');
  const [note, setNote] = useState('');
  const [phone, setPhone] = useState('');
  const [mode, setMode] = useState<'4g' | 'vowifi' | 'dual'>('4g');
  const [vwEnabled, setVwEnabled] = useState(false);
  const [vwPreset, setVwPreset] = useState('');
  const [vwEpdg, setVwEpdg] = useState('');
  const [vwProxy, setVwProxy] = useState('');
  const [vwAutoSwitch, setVwAutoSwitch] = useState(false);
  const [probeRes, setProbeRes] = useState<ProbeResult | null>(null);
  const [probing, setProbing] = useState(false);
  const [simInfo, setSimInfo] = useState<SIMIdentity | null>(null);
  const [readingSim, setReadingSim] = useState(false);
  const [busyId, setBusyId] = useState<string | null>(null);

  const openEdit = (sl: Slot) => {
    setEditing(sl);
    setAlias(sl.alias || '');
    setNote(sl.note || '');
    setPhone(sl.phone_number || '');
    setMode(sl.mode || '4g');
    setVwEnabled(Boolean(sl.vowifi?.enabled || sl.mode === 'vowifi' || sl.mode === 'dual'));
    setVwPreset(sl.vowifi?.carrier_preset || '');
    setVwEpdg(sl.vowifi?.epdg_host || '');
    setVwProxy(sl.vowifi?.proxy_url || '');
    setVwAutoSwitch(Boolean(sl.vowifi?.auto_radio_switch));
    setProbeRes(null);
    setSimInfo(null);
  };

  const handleReadSIM = async () => {
    if (!editing) return;
    setReadingSim(true);
    try {
      const info = await api.readSIMIdentity(editing.id);
      setSimInfo(info);
      if (info.epdg_host && !vwEpdg) {
        setVwEpdg(info.epdg_host);
      }
      notify(`已读取 SIM 身份：MCC ${info.mcc} / MNC ${info.mnc}`);
    } catch (e: any) {
      notify(e.message, 'err');
    } finally {
      setReadingSim(false);
    }
  };

  const handleToggleVoWiFi = async (sl: Slot) => {
    setBusyId(sl.id);
    try {
      const st = sl.vowifi?.ims_state;
      if (st === 'registered' || st === 'authenticating' || st === 'tunnel_up') {
        await api.disconnectVoWiFi(sl.id);
        notify(`已断开「${sl.alias}」VoWiFi 隧道`);
      } else {
        await api.connectVoWiFi(sl.id);
        notify(`正在发起「${sl.alias}」ePDG + IMS 握手，可在 AT 终端查看实时日志`);
      }
      onRefresh();
    } catch (e: any) {
      notify(e.message, 'err');
    } finally {
      setBusyId(null);
    }
  };

  const handleSave = async () => {
    if (!editing) return;
    try {
      await api.updateSlot(editing.id, {
        alias: alias.trim() || editing.alias,
        note: note.trim(),
        phone_number: phone.trim(),
        mode,
        vowifi: {
          ...editing.vowifi,
          enabled: mode === 'vowifi' || mode === 'dual' || vwEnabled,
          carrier_preset: vwPreset,
          epdg_host: vwEpdg.trim(),
          proxy_url: vwProxy.trim(),
          auto_radio_switch: vwAutoSwitch,
        },
      });
      notify('卡槽配置已保存');
      setEditing(null);
      onRefresh();
    } catch (e: any) {
      notify(e.message, 'err');
    }
  };

  const handleProbe = async () => {
    if (!editing) return;
    setProbing(true);
    setProbeRes(null);
    try {
      const res = await api.probeVoWiFi(editing.id, vwEpdg, vwProxy);
      setProbeRes(res);
    } catch (e: any) {
      notify(e.message, 'err');
    } finally {
      setProbing(false);
    }
  };

  const handleAddVirtual = async (kind: '4g' | 'vowifi') => {
    try {
      const sl = await api.createVirtualSlot(kind);
      notify(`已添加虚拟卡槽：${sl.alias}`);
      onRefresh();
    } catch (e: any) {
      notify(e.message, 'err');
    }
  };

  const handleSimulateSMS = async (sl: Slot) => {
    setBusyId(sl.id);
    try {
      await api.simulateSMS(sl.id);
      notify(`已向「${sl.alias}」注入一条测试短信`);
    } catch (e: any) {
      notify(e.message, 'err');
    } finally {
      setBusyId(null);
    }
  };

  const handleReset = async (sl: Slot) => {
    setBusyId(sl.id);
    try {
      await api.resetSlot(sl.id);
      notify(`已触发「${sl.alias}」硬重启`);
    } catch (e: any) {
      notify(e.message, 'err');
    } finally {
      setBusyId(null);
    }
  };

  const handleDelete = async (sl: Slot) => {
    try {
      await api.deleteSlot(sl.id);
      notify(`已移除卡槽「${sl.alias}」`);
      onRefresh();
    } catch (e: any) {
      notify(e.message, 'err');
    }
  };

  // Adaptive grid: single slot looks spacious & focused, multiple slots flow into a crisp grid
  const gridClass =
    slots.length <= 1
      ? 'grid grid-cols-1 max-w-2xl gap-4'
      : slots.length === 2
      ? 'grid grid-cols-1 lg:grid-cols-2 gap-4'
      : 'grid grid-cols-1 md:grid-cols-2 xl:grid-cols-3 gap-4';

  return (
    <div className="space-y-6">
      {/* Header toolbar */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-xl font-semibold text-slate-900 tracking-tight">卡槽与设备</h1>
          <p className="text-sm text-slate-500 mt-0.5">
            自动监听 USB Hub 热插拔 · 支持 1 至多张国内 4G VoLTE 卡与海外软件 VoWiFi 卡混插
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <button
            onClick={() => handleAddVirtual('4g')}
            className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg text-xs font-medium bg-white border border-slate-200 text-slate-700 hover:bg-slate-50 shadow-xs transition cursor-pointer"
          >
            <Plus className="w-3.5 h-3.5 text-indigo-600" />
            模拟国内 4G 卡
          </button>
          <button
            onClick={() => handleAddVirtual('vowifi')}
            className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg text-xs font-medium bg-white border border-slate-200 text-slate-700 hover:bg-slate-50 shadow-xs transition cursor-pointer"
          >
            <Wifi className="w-3.5 h-3.5 text-sky-600" />
            模拟海外 VoWiFi 卡
          </button>
        </div>
      </div>

      {/* Empty state */}
      {slots.length === 0 ? (
        <div className="bg-white border border-dashed border-slate-300 rounded-2xl p-12 text-center">
          <div className="w-12 h-12 rounded-2xl bg-indigo-50 text-indigo-600 flex items-center justify-center mx-auto mb-4">
            <Cpu className="w-6 h-6" />
          </div>
          <h2 className="text-base font-semibold text-slate-900">等待插入 4G 模组或 USB 读卡器</h2>
          <p className="text-sm text-slate-500 max-w-md mx-auto mt-1.5">
            将刷好透传固件的 ML307A/Y、移远 4G 模组或 PC/SC 读卡器插入有源 USB Hub，M-SMS 会在 4 秒内自动发现并上线。你也可以先点右上角添加虚拟卡槽体验完整界面与转发测试。
          </p>
        </div>
      ) : (
        <div className={gridClass}>
          {slots.map((sl) => {
            const isOnline = sl.status === 'online' || sl.status === 'virtual';
            const isVoWiFi = sl.mode === 'vowifi' || sl.mode === 'dual';
            return (
              <div
                key={sl.id}
                className="group bg-white rounded-2xl border border-slate-200/90 p-5 shadow-xs hover:shadow-md hover:border-indigo-200/80 transition-all flex flex-col justify-between"
              >
                <div>
                  {/* Top row: status + name + signal */}
                  <div className="flex items-start justify-between gap-3">
                    <div className="flex items-center gap-3 min-w-0">
                      <div
                        className={`w-10 h-10 rounded-xl flex items-center justify-center shrink-0 ${
                          sl.mode === 'vowifi'
                            ? 'bg-sky-50 text-sky-600'
                            : isOnline
                            ? 'bg-indigo-50 text-indigo-600'
                            : 'bg-slate-100 text-slate-400'
                        }`}
                      >
                        {sl.mode === 'vowifi' ? <Globe className="w-5 h-5" /> : <Radio className="w-5 h-5" />}
                      </div>
                      <div className="min-w-0">
                        <div className="flex items-center gap-2">
                          <h3 className="font-semibold text-slate-900 truncate">{sl.alias || sl.id}</h3>
                          {sl.virtual && (
                            <span className="px-1.5 py-0.5 rounded text-[10px] font-medium bg-amber-50 text-amber-700 border border-amber-200/80">
                              虚拟演示
                            </span>
                          )}
                        </div>
                        {sl.note && (
                          <p className="text-xs text-slate-600 truncate mt-0.5">{sl.note}</p>
                        )}
                        <p className="text-xs text-slate-400 truncate mt-0.5">
                          {sl.phone_number || sl.operator || '未识别运营商'} · {sl.port}
                        </p>
                      </div>
                    </div>

                    <div className="flex items-center gap-2 shrink-0">
                      <SignalBars percent={sl.signal_percent} online={isOnline} />
                      <span
                        className={`inline-flex items-center gap-1 px-2 py-0.5 rounded-full text-[11px] font-medium ${
                          isOnline
                            ? 'bg-emerald-50 text-emerald-700'
                            : sl.status === 'no_sim'
                            ? 'bg-amber-50 text-amber-700'
                            : 'bg-slate-100 text-slate-500'
                        }`}
                      >
                        <span
                          className={`w-1.5 h-1.5 rounded-full ${
                            isOnline
                              ? 'bg-emerald-500'
                              : sl.status === 'no_sim'
                              ? 'bg-amber-500'
                              : 'bg-slate-400'
                          }`}
                        />
                        {isOnline ? '在线' : sl.status === 'no_sim' ? '未插卡' : '离线'}
                      </span>
                    </div>
                  </div>

                  {/* Capability pills */}
                  <div className="flex flex-wrap items-center gap-1.5 mt-4">
                    <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded-md text-[11px] font-medium bg-slate-100 text-slate-700">
                      <Signal className="w-3 h-3 text-slate-500" />
                      {sl.network_type || 'Unknown'}
                    </span>

                    {sl.ims_registered ? (
                      <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded-md text-[11px] font-medium bg-emerald-50 text-emerald-700 border border-emerald-200/60">
                        <ShieldCheck className="w-3 h-3" />
                        VoLTE / IMS 已注册
                      </span>
                    ) : sl.volte_enabled ? (
                      <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded-md text-[11px] font-medium bg-blue-50 text-blue-700">
                        VoLTE 已开启
                      </span>
                    ) : null}

                    {isVoWiFi && (
                      <span
                        title={sl.vowifi?.last_error || ''}
                        className={`inline-flex items-center gap-1 px-2 py-0.5 rounded-md text-[11px] font-medium border ${
                          sl.vowifi?.cellular_fallback
                            ? 'bg-amber-50 text-amber-700 border-amber-200/70'
                            : sl.vowifi?.ims_state === 'registered'
                            ? 'bg-emerald-50 text-emerald-700 border-emerald-200/70'
                            : sl.vowifi?.ims_state === 'authenticating' || sl.vowifi?.ims_state === 'tunnel_up'
                            ? 'bg-amber-50 text-amber-700 border-amber-200/70 animate-pulse'
                            : sl.vowifi?.ims_state === 'error'
                            ? 'bg-rose-50 text-rose-700 border-rose-200/70'
                            : 'bg-sky-50 text-sky-700 border-sky-200/60'
                        }`}
                      >
                        <Wifi className="w-3 h-3" />
                        {sl.vowifi?.cellular_fallback
                          ? '蜂窝漫游兜底 (无数据)'
                          : sl.vowifi?.ims_state === 'registered'
                          ? sl.vowifi?.auto_radio_switch
                            ? 'VoWiFi · 蜂窝已关'
                            : 'VoWiFi · IMS 已注册'
                          : sl.vowifi?.ims_state === 'authenticating'
                          ? sl.vowifi?.retry_count
                            ? `VoWiFi 重试中 (${sl.vowifi.retry_count}/3)`
                            : 'VoWiFi · EAP-AKA 握手中'
                          : sl.vowifi?.ims_state === 'tunnel_up'
                          ? 'VoWiFi · 隧道已建 / IMS 注册中'
                          : sl.vowifi?.ims_state === 'error'
                          ? 'VoWiFi · 连接失败'
                          : 'VoWiFi · 未连接'}
                      </span>
                    )}

                    {sl.unread_count > 0 && (
                      <span className="inline-flex items-center px-2 py-0.5 rounded-md text-[11px] font-semibold bg-rose-50 text-rose-600">
                        {sl.unread_count} 条未读
                      </span>
                    )}
                  </div>

                  {/* Hardware details */}
                  <div className="mt-4 pt-3 border-t border-slate-100 grid grid-cols-2 gap-x-3 gap-y-1.5 text-xs">
                    <div className="text-slate-400">模组型号</div>
                    <div className="text-slate-700 font-mono truncate text-right">{sl.model || '-'}</div>
                    <div className="text-slate-400">ICCID</div>
                    <div className="text-slate-700 font-mono truncate text-right">
                      {sl.iccid ? `${sl.iccid.slice(0, 6)}••••${sl.iccid.slice(-4)}` : '-'}
                    </div>
                    {isVoWiFi && (
                      <>
                        <div className="text-slate-400">ePDG 网关</div>
                        <div className="text-sky-700 font-mono truncate text-right">
                          {sl.vowifi?.epdg_host || '未设置'}
                        </div>
                      </>
                    )}
                  </div>
                </div>

                {/* Card actions */}
                <div className="mt-4 pt-3 border-t border-slate-100 flex items-center justify-between gap-2">
                  <div className="flex items-center gap-1.5">
                    <button
                      onClick={() => onOpenMessages(sl.id)}
                      className="px-2.5 py-1.5 rounded-lg text-xs font-medium bg-indigo-50 text-indigo-700 hover:bg-indigo-100 transition cursor-pointer"
                    >
                      查看短信
                    </button>
                    {isVoWiFi && (
                      <button
                        onClick={() => handleToggleVoWiFi(sl)}
                        disabled={busyId === sl.id}
                        className={`inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg text-xs font-medium transition cursor-pointer ${
                          sl.vowifi?.ims_state === 'registered' ||
                          sl.vowifi?.ims_state === 'authenticating' ||
                          sl.vowifi?.ims_state === 'tunnel_up'
                            ? 'bg-rose-50 text-rose-700 hover:bg-rose-100'
                            : 'bg-sky-50 text-sky-700 hover:bg-sky-100'
                        }`}
                      >
                        <Wifi className="w-3.5 h-3.5" />
                        {sl.vowifi?.ims_state === 'registered' ||
                        sl.vowifi?.ims_state === 'authenticating' ||
                        sl.vowifi?.ims_state === 'tunnel_up'
                          ? '断开 VoWiFi'
                          : '连接 VoWiFi'}
                      </button>
                    )}
                    <button
                      onClick={() => openEdit(sl)}
                      className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg text-xs font-medium bg-slate-100 text-slate-700 hover:bg-slate-200/70 transition cursor-pointer"
                    >
                      <Settings2 className="w-3.5 h-3.5" />
                      配置
                    </button>
                    <button
                      onClick={() => onOpenConsole(sl.id)}
                      className="px-2 py-1.5 rounded-lg text-xs font-mono text-slate-600 hover:bg-slate-100 transition cursor-pointer"
                      title="打开 AT 终端"
                    >
                      AT
                    </button>
                  </div>

                  <div className="flex items-center gap-1">
                    <button
                      onClick={() => handleSimulateSMS(sl)}
                      disabled={busyId === sl.id}
                      title="注入测试短信（验证验证码提取和渠道转发）"
                      className="p-1.5 rounded-lg text-slate-400 hover:text-indigo-600 hover:bg-indigo-50 transition cursor-pointer"
                    >
                      <MessageSquarePlus className="w-4 h-4" />
                    </button>
                    <button
                      onClick={() => handleReset(sl)}
                      disabled={busyId === sl.id}
                      title="硬重启模组"
                      className="p-1.5 rounded-lg text-slate-400 hover:text-amber-600 hover:bg-amber-50 transition cursor-pointer"
                    >
                      <RotateCw className={`w-4 h-4 ${busyId === sl.id ? 'animate-spin' : ''}`} />
                    </button>
                    {(sl.virtual || sl.status === 'offline') && (
                      <button
                        onClick={() => handleDelete(sl)}
                        title="移除卡槽"
                        className="p-1.5 rounded-lg text-slate-400 hover:text-rose-600 hover:bg-rose-50 transition cursor-pointer"
                      >
                        <Trash2 className="w-4 h-4" />
                      </button>
                    )}
                  </div>
                </div>
              </div>
            );
          })}
        </div>
      )}

      {/* Slot & VoWiFi Settings Modal */}
      {editing && (
        <div className="fixed inset-0 z-50 bg-slate-900/40 backdrop-blur-xs flex items-center justify-center p-4">
          <div className="bg-white rounded-2xl shadow-xl border border-slate-200 w-full max-w-lg overflow-hidden">
            <div className="px-6 py-4 border-b border-slate-100 flex items-center justify-between">
              <div>
                <h2 className="text-base font-semibold text-slate-900">卡槽与 VoWiFi 配置</h2>
                <p className="text-xs text-slate-500 mt-0.5 font-mono">{editing.id}</p>
              </div>
              <button
                onClick={() => setEditing(null)}
                className="p-1.5 rounded-lg text-slate-400 hover:bg-slate-100 cursor-pointer"
              >
                <X className="w-4 h-4" />
              </button>
            </div>

            <div className="p-6 space-y-4 max-h-[75vh] overflow-y-auto">
              <div className="grid grid-cols-2 gap-3">
                <div>
                  <label className="block text-xs font-medium text-slate-600 mb-1">SIM 卡简称</label>
                  <input
                    value={alias}
                    onChange={(e) => setAlias(e.target.value)}
                    placeholder="如：主号联通 / 美卡 Ultra"
                    className="w-full px-3 py-2 rounded-lg border border-slate-200 text-sm focus:outline-none focus:ring-2 focus:ring-indigo-500/30 focus:border-indigo-500"
                  />
                </div>
                <div>
                  <label className="block text-xs font-medium text-slate-600 mb-1">本机号码（可选）</label>
                  <input
                    value={phone}
                    onChange={(e) => setPhone(e.target.value)}
                    placeholder="+86 / +1 ..."
                    className="w-full px-3 py-2 rounded-lg border border-slate-200 text-sm focus:outline-none focus:ring-2 focus:ring-indigo-500/30 focus:border-indigo-500"
                  />
                </div>
              </div>

              <div>
                <label className="block text-xs font-medium text-slate-600 mb-1">备注说明（可选）</label>
                <input
                  value={note}
                  onChange={(e) => setNote(e.target.value)}
                  placeholder="如：8元保号 / 绑定美区 Apple ID"
                  className="w-full px-3 py-2 rounded-lg border border-slate-200 text-sm focus:outline-none focus:ring-2 focus:ring-indigo-500/30 focus:border-indigo-500"
                />
              </div>

              <div>
                <label className="block text-xs font-medium text-slate-600 mb-1.5">接收通道模式</label>
                <div className="grid grid-cols-3 gap-2">
                  {[
                    { id: '4g', label: '4G 蜂窝', desc: '国内三网 / 漫游' },
                    { id: 'vowifi', label: '软件 VoWiFi', desc: '海外卡 (路线 A)' },
                    { id: 'dual', label: '双模兜底', desc: '4G + VoWiFi' },
                  ].map((opt) => (
                    <button
                      key={opt.id}
                      type="button"
                      onClick={() => {
                        setMode(opt.id as any);
                        setVwEnabled(opt.id !== '4g');
                      }}
                      className={`p-2.5 rounded-xl border text-left transition cursor-pointer ${
                        mode === opt.id
                          ? 'border-indigo-500 bg-indigo-50/70 text-indigo-900'
                          : 'border-slate-200 hover:bg-slate-50 text-slate-700'
                      }`}
                    >
                      <div className="text-xs font-semibold">{opt.label}</div>
                      <div className="text-[11px] text-slate-500 mt-0.5">{opt.desc}</div>
                    </button>
                  ))}
                </div>
              </div>

              {(mode === 'vowifi' || mode === 'dual') && (
                <div className="rounded-xl bg-sky-50/60 border border-sky-200/70 p-4 space-y-3">
                  <div className="flex items-center justify-between">
                    <span className="text-xs font-semibold text-sky-900 flex items-center gap-1.5">
                      <Wifi className="w-3.5 h-3.5" />
                      路线 A · 软件 Wi-Fi Calling (ePDG + IMS)
                    </span>
                  </div>

                  <div>
                    <label className="block text-xs font-medium text-slate-600 mb-1">运营商预设</label>
                    <select
                      value={vwPreset}
                      onChange={(e) => {
                        const val = e.target.value;
                        setVwPreset(val);
                        const found = presets.find((p) => p.id === val);
                        if (found) setVwEpdg(found.epdg_host);
                      }}
                      className="w-full px-3 py-2 rounded-lg border border-slate-200 bg-white text-sm focus:outline-none focus:ring-2 focus:ring-sky-500/30"
                    >
                      <option value="">自定义 ePDG 域名</option>
                      {presets.map((p) => (
                        <option key={p.id} value={p.id}>
                          [{p.country}] {p.name}
                        </option>
                      ))}
                    </select>
                  </div>

                  <div>
                    <label className="block text-xs font-medium text-slate-600 mb-1">ePDG 服务器域名</label>
                    <input
                      value={vwEpdg}
                      onChange={(e) => setVwEpdg(e.target.value)}
                      placeholder="epdg.epc.mnc260.mcc310.pub.3gppnetwork.org"
                      className="w-full px-3 py-2 rounded-lg border border-slate-200 bg-white font-mono text-xs focus:outline-none focus:ring-2 focus:ring-sky-500/30"
                    />
                  </div>

                  <div>
                    <label className="block text-xs font-medium text-slate-600 mb-1">
                      独立代理出口（需支持 UDP 转发，留空直连）
                    </label>
                    <input
                      value={vwProxy}
                      onChange={(e) => setVwProxy(e.target.value)}
                      placeholder="socks5://127.0.0.1:7890"
                      className="w-full px-3 py-2 rounded-lg border border-slate-200 bg-white font-mono text-xs focus:outline-none focus:ring-2 focus:ring-sky-500/30"
                    />
                  </div>

                  <label className="flex items-start gap-2.5 pt-1 cursor-pointer">
                    <input
                      type="checkbox"
                      checked={vwAutoSwitch}
                      onChange={(e) => setVwAutoSwitch(e.target.checked)}
                      className="mt-0.5 rounded border-slate-300 text-indigo-600 focus:ring-indigo-500"
                    />
                    <span className="text-xs text-slate-700 leading-relaxed">
                      <span className="font-medium text-slate-900">
                        智能蜂窝切换（VoWiFi 正常自动关蜂窝，异常重试 3 次恢复漫游 · 禁数据）
                      </span>
                      <span className="block text-[11px] text-slate-500 mt-0.5">
                        VoWiFi 注册成功后下发 AT+CFUN=4 关闭蜂窝射频；若连续重试 3 次仍异常，关闭数据连接并恢复纯短信蜂窝漫游兜底。
                      </span>
                    </span>
                  </label>

                  <div className="flex flex-wrap items-center gap-2 pt-1">
                    <button
                      type="button"
                      onClick={handleReadSIM}
                      disabled={readingSim}
                      className="px-3 py-1.5 rounded-lg text-xs font-medium bg-white border border-sky-200 text-sky-700 hover:bg-sky-100/60 transition cursor-pointer"
                    >
                      {readingSim ? '读取中...' : 'APDU 读取 SIM/ISIM 身份'}
                    </button>
                    <button
                      type="button"
                      onClick={handleProbe}
                      disabled={probing}
                      className="px-3 py-1.5 rounded-lg text-xs font-medium bg-white border border-sky-200 text-sky-700 hover:bg-sky-100/60 transition cursor-pointer"
                    >
                      {probing ? '检测中...' : '检测 ePDG DNS 与代理连通性'}
                    </button>
                  </div>

                  {simInfo && (
                    <div className="p-3 rounded-lg bg-white border border-sky-200/80 text-[11px] font-mono space-y-1 text-slate-700">
                      <div>MCC/MNC: {simInfo.mcc}/{simInfo.mnc} (len={simInfo.mnc_length})</div>
                      <div className="truncate">USIM AID: {simInfo.usim_aid || '-'}</div>
                      <div className="truncate">ISIM AID: {simInfo.isim_aid || '(USIM derived)'}</div>
                      <div className="truncate">IMPI: {simInfo.impi || '-'}</div>
                      <div className="truncate">ePDG: {simInfo.epdg_host || '-'}</div>
                    </div>
                  )}

                  {probeRes && (
                    <div
                      className={`p-3 rounded-lg text-xs space-y-1 ${
                        probeRes.ready
                          ? 'bg-emerald-50 text-emerald-800 border border-emerald-200'
                          : 'bg-rose-50 text-rose-800 border border-rose-200'
                      }`}
                    >
                      <div className="font-medium flex items-center gap-1.5">
                        {probeRes.ready ? (
                          <CheckCircle2 className="w-3.5 h-3.5" />
                        ) : (
                          <AlertCircle className="w-3.5 h-3.5" />
                        )}
                        {probeRes.ready ? 'ePDG 与代理预检通过' : probeRes.error || '预检未通过'}
                      </div>
                      <div className="text-[11px] opacity-85">{probeRes.proxy_note}</div>
                      {probeRes.resolved_ips?.length > 0 && (
                        <div className="font-mono text-[11px] opacity-85">
                          IP: {probeRes.resolved_ips.slice(0, 3).join(', ')}
                        </div>
                      )}
                    </div>
                  )}
                </div>
              )}
            </div>

            <div className="px-6 py-3.5 bg-slate-50 border-t border-slate-100 flex justify-end gap-2">
              <button
                onClick={() => setEditing(null)}
                className="px-4 py-2 rounded-lg text-xs font-medium text-slate-600 hover:bg-slate-200/70 cursor-pointer"
              >
                取消
              </button>
              <button
                onClick={handleSave}
                className="px-4 py-2 rounded-lg text-xs font-medium bg-indigo-600 text-white hover:bg-indigo-700 shadow-xs cursor-pointer"
              >
                保存配置
              </button>
            </div>
          </div>
        </div>
      )}
    </div>
  );
};
