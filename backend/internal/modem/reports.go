package modem

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/m-sms/m-sms/internal/forwarder"
	"github.com/m-sms/m-sms/internal/model"
)

func (m *Manager) dailyReportLoop(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-m.stopCh:
			return
		case <-ticker.C:
			cfg, err := m.store.GetReportConfig()
			if err != nil || !cfg.DailyEnabled {
				continue
			}
			now := time.Now()
			today := now.Format("2006-01-02")
			if cfg.LastDailyReportDate == today {
				continue
			}
			target := strings.TrimSpace(cfg.DailyTime)
			if target == "" {
				target = "09:00"
			}
			if now.Format("15:04") >= target {
				cfg.LastDailyReportDate = today
				_ = m.store.SaveReportConfig(cfg)
				_, _ = m.SendDailyStatusReport(ctx)
			}
		}
	}
}

// SendDailyStatusReport compiles a live online status report across all SIM slots
// and dispatches it through all enabled forwarding channels.
func (m *Manager) SendDailyStatusReport(ctx context.Context) (int, error) {
	slots, err := m.store.ListSlots()
	if err != nil {
		return 0, err
	}
	recent24h, _ := m.store.CountMessagesSince(time.Now().Add(-24 * time.Hour))

	online := 0
	vowifiReady := 0
	for _, sl := range slots {
		if sl.Status == "online" || sl.Status == "virtual" {
			online++
		}
		if sl.VoWiFi.IMSState == "registered" {
			vowifiReady++
		}
	}

	now := time.Now()
	title := fmt.Sprintf("📊 M-SMS 在网状态报告 (%d/%d 在线)", online, len(slots))

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("报告时间: %s\n", now.Format("2006-01-02 15:04:05")))
	sb.WriteString(fmt.Sprintf("在线概览: %d / %d 张卡在线 · VoWiFi 已注册 %d · 近24h收信 %d 条\n", online, len(slots), vowifiReady, recent24h))

	if len(slots) == 0 {
		sb.WriteString("\n当前无已记录卡槽。")
	} else {
		sb.WriteString("\n卡槽明细:\n")
		for _, sl := range slots {
			name := sl.Alias
			if name == "" {
				name = sl.ID
			}
			icon := "🔴"
			stateLabel := "离线"
			if sl.Status == "online" || sl.Status == "virtual" {
				icon = "🟢"
				stateLabel = "在线"
			} else if sl.Status == "no_sim" {
				icon = "🟡"
				stateLabel = "未插卡"
			}

			modeDetail := sl.NetworkType
			if modeDetail == "" {
				modeDetail = strings.ToUpper(sl.Mode)
			}
			if sl.VoWiFi.IMSState == "registered" {
				if sl.VoWiFi.AutoRadioSwitch {
					modeDetail = "VoWiFi 已注册 (蜂窝已关)"
				} else {
					modeDetail = "VoWiFi 已注册"
				}
			} else if sl.VoWiFi.CellularFallback {
				modeDetail = "蜂窝漫游兜底 (无数据)"
			} else if sl.Status == "online" && sl.SignalPercent > 0 {
				modeDetail = fmt.Sprintf("%s · 信号 %d%%", modeDetail, sl.SignalPercent)
			}

			phonePart := ""
			if sl.PhoneNumber != "" {
				phonePart = " (" + sl.PhoneNumber + ")"
			}
			sb.WriteString(fmt.Sprintf("%s %s%s — %s | %s\n", icon, name, phonePart, stateLabel, modeDetail))
		}
	}

	sent, err := m.dispatchSystemNotice(ctx, "", "status.daily_report", title, strings.TrimSpace(sb.String()))
	return sent, err
}

func (m *Manager) notifyDeviceStatus(sl model.Slot, online bool) {
	if sl.Virtual {
		return
	}
	cfg, err := m.store.GetReportConfig()
	if err != nil {
		return
	}
	if online && !cfg.NotifyDeviceOnline {
		return
	}
	if !online && !cfg.NotifyDeviceOffline {
		return
	}

	name := sl.Alias
	if name == "" {
		name = sl.ID
	}
	var title, eventType string
	if online {
		title = fmt.Sprintf("🟢 设备已连接 · %s", name)
		eventType = "device.online"
	} else {
		title = fmt.Sprintf("🔴 设备已离线 · %s", name)
		eventType = "device.offline"
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("卡槽: %s\n", name))
	if sl.PhoneNumber != "" {
		sb.WriteString(fmt.Sprintf("号码: %s\n", sl.PhoneNumber))
	}
	if sl.Operator != "" {
		sb.WriteString(fmt.Sprintf("运营商: %s\n", sl.Operator))
	}
	sb.WriteString(fmt.Sprintf("端口/读卡器: %s\n", sl.Port))
	if online {
		sb.WriteString(fmt.Sprintf("当前状态: %s (模式: %s)\n", sl.NetworkType, strings.ToUpper(sl.Mode)))
	} else {
		sb.WriteString("当前状态: 已断开连接 / 拔出\n")
	}
	sb.WriteString(fmt.Sprintf("时间: %s", time.Now().Format("2006-01-02 15:04:05")))

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	m.emit(model.Event{
		Type:      "system_notice",
		Payload:   map[string]string{"event": eventType, "title": title, "body": sb.String()},
		Timestamp: time.Now(),
	})
	_, _ = m.dispatchSystemNotice(ctx, sl.ID, eventType, title, sb.String())
}

func (m *Manager) notifyVoWiFiFallback(sl model.Slot, reason string) {
	cfg, err := m.store.GetReportConfig()
	if err != nil || !cfg.NotifyVoWiFiAlert {
		return
	}
	name := sl.Alias
	if name == "" {
		name = sl.ID
	}
	title := fmt.Sprintf("⚠️ VoWiFi 异常兜底 · %s", name)
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("卡槽: %s\n", name))
	if sl.PhoneNumber != "" {
		sb.WriteString(fmt.Sprintf("号码: %s\n", sl.PhoneNumber))
	}
	sb.WriteString("触发原因: VoWiFi 连续重试 3 次均失败\n")
	if reason != "" {
		sb.WriteString(fmt.Sprintf("错误详情: %s\n", reason))
	}
	if sl.VoWiFi.CellularFallback {
		sb.WriteString("当前措施: 已自动恢复蜂窝漫游待机（仅短信，已关闭数据连接）\n")
	} else {
		sb.WriteString("当前措施: VoWiFi 已暂停等待人工排查\n")
	}
	sb.WriteString(fmt.Sprintf("时间: %s", time.Now().Format("2006-01-02 15:04:05")))

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	m.emit(model.Event{
		Type:      "system_notice",
		Payload:   map[string]string{"event": "vowifi.fallback", "title": title, "body": sb.String()},
		Timestamp: time.Now(),
	})
	_, _ = m.dispatchSystemNotice(ctx, sl.ID, "vowifi.fallback", title, sb.String())
}

func (m *Manager) dispatchSystemNotice(ctx context.Context, slotID, eventType, title, body string) (int, error) {
	fws, err := m.store.ListForwarders()
	if err != nil {
		return 0, err
	}
	sent := 0
	var lastErr error
	for _, fw := range fws {
		if !fw.Enabled {
			continue
		}
		// If notice is scoped to a specific slot, respect forwarder's slot filter
		if slotID != "" && len(fw.SlotIDs) > 0 {
			matched := false
			for _, id := range fw.SlotIDs {
				if id == slotID {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		cctx, cancel := context.WithTimeout(ctx, 12*time.Second)
		err := forwarder.SendNotice(cctx, fw, eventType, title, body)
		cancel()

		logEntry := model.ForwardLog{
			MessageID:     0,
			ForwarderID:   fw.ID,
			ForwarderName: fw.Name + " (" + eventType + ")",
			Status:        "ok",
			Timestamp:     time.Now(),
		}
		if err != nil {
			logEntry.Status = "error"
			logEntry.Error = err.Error()
			lastErr = err
		} else {
			sent++
		}
		logEntry.ID, _ = m.store.InsertForwardLog(logEntry)
		m.emit(model.Event{Type: "forward_log", Payload: logEntry, Timestamp: time.Now()})
	}
	if sent == 0 && lastErr != nil {
		return 0, lastErr
	}
	return sent, nil
}
