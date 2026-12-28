package forwarder

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/m-sms/m-sms/internal/model"
)

var httpClient = &http.Client{Timeout: 12 * time.Second}

// Match checks whether a forwarder should handle a given message.
func Match(f model.Forwarder, msg model.Message) bool {
	if !f.Enabled {
		return false
	}
	if len(f.SlotIDs) > 0 {
		matched := false
		for _, id := range f.SlotIDs {
			if id == msg.SlotID {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	if strings.TrimSpace(f.KeywordFilter) != "" {
		keywords := strings.Split(f.KeywordFilter, ",")
		haystack := strings.ToLower(msg.Content + " " + msg.Peer)
		found := false
		for _, kw := range keywords {
			kw = strings.TrimSpace(strings.ToLower(kw))
			if kw != "" && strings.Contains(haystack, kw) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func formatTitle(msg model.Message) string {
	slot := msg.SlotAlias
	if slot == "" {
		slot = msg.SlotID
	}
	if msg.OTPCode != "" {
		return fmt.Sprintf("[%s] 验证码 %s", slot, msg.OTPCode)
	}
	return fmt.Sprintf("[%s] 新短信", slot)
}

func formatBody(msg model.Message) string {
	slot := msg.SlotAlias
	if slot == "" {
		slot = msg.SlotID
	}
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("卡槽: %s (%s)\n", slot, strings.ToUpper(msg.Channel)))
	sb.WriteString(fmt.Sprintf("来自: %s\n", msg.Peer))
	if msg.OTPCode != "" {
		sb.WriteString(fmt.Sprintf("验证码: %s\n", msg.OTPCode))
	}
	sb.WriteString(fmt.Sprintf("时间: %s\n", msg.Timestamp.Format("2006-01-02 15:04:05")))
	sb.WriteString("内容:\n")
	sb.WriteString(msg.Content)
	return sb.String()
}

// Send dispatches an SMS message to a configured channel.
func Send(ctx context.Context, f model.Forwarder, msg model.Message) error {
	switch f.Type {
	case "telegram":
		return sendTelegram(ctx, f.Config, msg)
	case "feishu":
		return sendFeishu(ctx, f.Config, msg)
	case "wecom":
		return sendWeCom(ctx, f.Config, msg)
	case "dingtalk":
		return sendDingTalk(ctx, f.Config, msg)
	case "bark":
		return sendBark(ctx, f.Config, msg)
	case "webhook":
		return sendWebhook(ctx, f.Config, msg)
	default:
		return fmt.Errorf("unsupported forwarder type: %s", f.Type)
	}
}

// SendNotice dispatches a system status/device/VoWiFi report to a configured channel.
func SendNotice(ctx context.Context, f model.Forwarder, eventType, title, body string) error {
	switch f.Type {
	case "telegram":
		token := strings.TrimSpace(f.Config["bot_token"])
		chatID := strings.TrimSpace(f.Config["chat_id"])
		if token == "" || chatID == "" {
			return fmt.Errorf("telegram bot_token and chat_id are required")
		}
		apiBase := strings.TrimRight(strings.TrimSpace(f.Config["api_base"]), "/")
		if apiBase == "" {
			apiBase = "https://api.telegram.org"
		}
		return postJSON(ctx, fmt.Sprintf("%s/bot%s/sendMessage", apiBase, token), map[string]any{
			"chat_id": chatID,
			"text":    fmt.Sprintf("%s\n\n%s", title, body),
		}, nil)
	case "feishu":
		hook := strings.TrimSpace(f.Config["webhook_url"])
		if hook == "" {
			return fmt.Errorf("feishu webhook_url is required")
		}
		payload := map[string]any{
			"msg_type": "text",
			"content":  map[string]string{"text": fmt.Sprintf("%s\n%s", title, body)},
		}
		if secret := strings.TrimSpace(f.Config["secret"]); secret != "" {
			ts := fmt.Sprintf("%d", time.Now().Unix())
			mac := hmac.New(sha256.New, []byte(ts+"\n"+secret))
			payload["timestamp"] = ts
			payload["sign"] = base64.StdEncoding.EncodeToString(mac.Sum(nil))
		}
		return postJSON(ctx, hook, payload, nil)
	case "wecom":
		hook := strings.TrimSpace(f.Config["webhook_url"])
		if hook == "" {
			return fmt.Errorf("wecom webhook_url is required")
		}
		return postJSON(ctx, hook, map[string]any{
			"msgtype": "text",
			"text":    map[string]string{"content": fmt.Sprintf("%s\n%s", title, body)},
		}, nil)
	case "dingtalk":
		hook := strings.TrimSpace(f.Config["webhook_url"])
		if hook == "" {
			return fmt.Errorf("dingtalk webhook_url is required")
		}
		if secret := strings.TrimSpace(f.Config["secret"]); secret != "" {
			ts := fmt.Sprintf("%d", time.Now().UnixMilli())
			mac := hmac.New(sha256.New, []byte(secret))
			mac.Write([]byte(ts + "\n" + secret))
			sign := url.QueryEscape(base64.StdEncoding.EncodeToString(mac.Sum(nil)))
			sep := "?"
			if strings.Contains(hook, "?") {
				sep = "&"
			}
			hook = fmt.Sprintf("%s%stimestamp=%s&sign=%s", hook, sep, ts, sign)
		}
		return postJSON(ctx, hook, map[string]any{
			"msgtype": "text",
			"text":    map[string]string{"content": fmt.Sprintf("%s\n%s", title, body)},
		}, nil)
	case "bark":
		server := strings.TrimRight(strings.TrimSpace(f.Config["server_url"]), "/")
		if server == "" {
			server = "https://api.day.app"
		}
		deviceKey := strings.TrimSpace(f.Config["device_key"])
		if deviceKey == "" {
			return fmt.Errorf("bark device_key is required")
		}
		return postJSON(ctx, server+"/push", map[string]any{
			"device_key": deviceKey,
			"title":      title,
			"body":       body,
			"group":      "M-SMS",
		}, nil)
	case "webhook":
		endpoint := strings.TrimSpace(f.Config["url"])
		if endpoint == "" {
			return fmt.Errorf("webhook url is required")
		}
		headers := map[string]string{}
		if token := strings.TrimSpace(f.Config["auth_header"]); token != "" {
			headers["Authorization"] = token
		}
		return postJSON(ctx, endpoint, map[string]any{
			"event":     eventType,
			"title":     title,
			"body":      body,
			"timestamp": time.Now().UTC().Format(time.RFC3339),
		}, headers)
	default:
		return fmt.Errorf("unsupported forwarder type: %s", f.Type)
	}
}

func postJSON(ctx context.Context, endpoint string, payload any, headers map[string]string) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}

func sendTelegram(ctx context.Context, cfg map[string]string, msg model.Message) error {
	token := strings.TrimSpace(cfg["bot_token"])
	chatID := strings.TrimSpace(cfg["chat_id"])
	if token == "" || chatID == "" {
		return fmt.Errorf("telegram bot_token and chat_id are required")
	}
	apiBase := strings.TrimRight(strings.TrimSpace(cfg["api_base"]), "/")
	if apiBase == "" {
		apiBase = "https://api.telegram.org"
	}
	endpoint := fmt.Sprintf("%s/bot%s/sendMessage", apiBase, token)
	text := fmt.Sprintf("📩 %s\n\n%s", formatTitle(msg), formatBody(msg))
	return postJSON(ctx, endpoint, map[string]any{
		"chat_id": chatID,
		"text":    text,
	}, nil)
}

func sendFeishu(ctx context.Context, cfg map[string]string, msg model.Message) error {
	hook := strings.TrimSpace(cfg["webhook_url"])
	if hook == "" {
		return fmt.Errorf("feishu webhook_url is required")
	}
	payload := map[string]any{
		"msg_type": "text",
		"content": map[string]string{
			"text": fmt.Sprintf("📩 %s\n%s", formatTitle(msg), formatBody(msg)),
		},
	}
	if secret := strings.TrimSpace(cfg["secret"]); secret != "" {
		ts := fmt.Sprintf("%d", time.Now().Unix())
		strToSign := ts + "\n" + secret
		mac := hmac.New(sha256.New, []byte(strToSign))
		payload["timestamp"] = ts
		payload["sign"] = base64.StdEncoding.EncodeToString(mac.Sum(nil))
	}
	return postJSON(ctx, hook, payload, nil)
}

func sendWeCom(ctx context.Context, cfg map[string]string, msg model.Message) error {
	hook := strings.TrimSpace(cfg["webhook_url"])
	if hook == "" {
		return fmt.Errorf("wecom webhook_url is required")
	}
	return postJSON(ctx, hook, map[string]any{
		"msgtype": "text",
		"text": map[string]string{
			"content": fmt.Sprintf("📩 %s\n%s", formatTitle(msg), formatBody(msg)),
		},
	}, nil)
}

func sendDingTalk(ctx context.Context, cfg map[string]string, msg model.Message) error {
	hook := strings.TrimSpace(cfg["webhook_url"])
	if hook == "" {
		return fmt.Errorf("dingtalk webhook_url is required")
	}
	if secret := strings.TrimSpace(cfg["secret"]); secret != "" {
		ts := fmt.Sprintf("%d", time.Now().UnixMilli())
		strToSign := ts + "\n" + secret
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write([]byte(strToSign))
		sign := url.QueryEscape(base64.StdEncoding.EncodeToString(mac.Sum(nil)))
		sep := "?"
		if strings.Contains(hook, "?") {
			sep = "&"
		}
		hook = fmt.Sprintf("%s%stimestamp=%s&sign=%s", hook, sep, ts, sign)
	}
	return postJSON(ctx, hook, map[string]any{
		"msgtype": "text",
		"text": map[string]string{
			"content": fmt.Sprintf("📩 %s\n%s", formatTitle(msg), formatBody(msg)),
		},
	}, nil)
}

func sendBark(ctx context.Context, cfg map[string]string, msg model.Message) error {
	server := strings.TrimRight(strings.TrimSpace(cfg["server_url"]), "/")
	if server == "" {
		server = "https://api.day.app"
	}
	deviceKey := strings.TrimSpace(cfg["device_key"])
	if deviceKey == "" {
		return fmt.Errorf("bark device_key is required")
	}
	payload := map[string]any{
		"device_key": deviceKey,
		"title":      formatTitle(msg),
		"body":       formatBody(msg),
		"group":      "M-SMS",
	}
	if msg.OTPCode != "" {
		payload["copy"] = msg.OTPCode
		payload["autoCopy"] = "1"
	}
	return postJSON(ctx, server+"/push", payload, nil)
}

func sendWebhook(ctx context.Context, cfg map[string]string, msg model.Message) error {
	endpoint := strings.TrimSpace(cfg["url"])
	if endpoint == "" {
		return fmt.Errorf("webhook url is required")
	}
	headers := map[string]string{}
	if token := strings.TrimSpace(cfg["auth_header"]); token != "" {
		headers["Authorization"] = token
	}
	return postJSON(ctx, endpoint, map[string]any{
		"event":     "sms.received",
		"title":     formatTitle(msg),
		"message":   msg,
		"timestamp": time.Now().UTC().Format(time.RFC3339),
	}, headers)
}
