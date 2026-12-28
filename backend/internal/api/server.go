package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/m-sms/m-sms/internal/forwarder"
	"github.com/m-sms/m-sms/internal/model"
	"github.com/m-sms/m-sms/internal/modem"
	"github.com/m-sms/m-sms/internal/simauth"
	"github.com/m-sms/m-sms/internal/store"
	"github.com/m-sms/m-sms/internal/vowifi"
)

type Server struct {
	store    *store.Store
	mgr      *modem.Manager
	webFS    fs.FS
	upgrader websocket.Upgrader

	wsMu    sync.RWMutex
	clients map[*websocket.Conn]struct{}
}

func NewServer(st *store.Store, webFS fs.FS) *Server {
	s := &Server{
		store: st,
		webFS: webFS,
		upgrader: websocket.Upgrader{
			CheckOrigin: func(r *http.Request) bool { return true },
		},
		clients: make(map[*websocket.Conn]struct{}),
	}
	s.mgr = modem.NewManager(st, s.Broadcast)
	return s
}

func (s *Server) Manager() *modem.Manager {
	return s.mgr
}

func (s *Server) Broadcast(ev model.Event) {
	raw, err := json.Marshal(ev)
	if err != nil {
		return
	}
	s.wsMu.RLock()
	defer s.wsMu.RUnlock()
	for c := range s.clients {
		_ = c.SetWriteDeadline(time.Now().Add(3 * time.Second))
		if err := c.WriteMessage(websocket.TextMessage, raw); err != nil {
			_ = c.Close()
		}
	}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("/api/health", s.handleHealth)
	mux.HandleFunc("/api/slots", s.handleSlots)
	mux.HandleFunc("/api/slots/virtual", s.handleCreateVirtualSlot)
	mux.HandleFunc("/api/slots/", s.handleSlotAction)
	mux.HandleFunc("/api/messages", s.handleMessages)
	mux.HandleFunc("/api/messages/read", s.handleMarkRead)
	mux.HandleFunc("/api/messages/", s.handleMessageAction)
	mux.HandleFunc("/api/forwarders", s.handleForwarders)
	mux.HandleFunc("/api/forwarders/", s.handleForwarderAction)
	mux.HandleFunc("/api/forward-logs", s.handleForwardLogs)
	mux.HandleFunc("/api/settings/reports", s.handleReportSettings)
	mux.HandleFunc("/api/reports/daily/send", s.handleSendDailyReport)
	mux.HandleFunc("/api/vowifi/presets", s.handleVoWiFiPresets)
	mux.HandleFunc("/api/pcsc/readers", s.handlePCSCReaders)
	mux.HandleFunc("/ws", s.handleWS)

	if s.webFS != nil {
		fileServer := http.FileServer(http.FS(s.webFS))
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/ws" {
				http.NotFound(w, r)
				return
			}
			// Try static asset first; fallback to index.html for SPA routes
			cleanPath := strings.TrimPrefix(r.URL.Path, "/")
			if cleanPath == "" {
				cleanPath = "index.html"
			}
			if _, err := fs.Stat(s.webFS, cleanPath); err != nil {
				r2 := r.Clone(r.Context())
				r2.URL.Path = "/"
				fileServer.ServeHTTP(w, r2)
				return
			}
			fileServer.ServeHTTP(w, r)
		})
	}

	return withCORS(mux)
}

func withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	slots, _ := s.store.ListSlots()
	online := 0
	for _, sl := range slots {
		if sl.Status == "online" || sl.Status == "virtual" {
			online++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"name":           "M-SMS",
		"version":        "0.3.0",
		"pcsc_available": simauth.PCSCAvailable(),
		"total_slots":    len(slots),
		"online_slots":   online,
		"time":           time.Now(),
	})
}

func (s *Server) handleReportSettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		cfg, err := s.store.GetReportConfig()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, cfg)
	case http.MethodPut, http.MethodPost:
		var req model.ReportConfig
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		cur, _ := s.store.GetReportConfig()
		if req.LastDailyReportDate == "" {
			req.LastDailyReportDate = cur.LastDailyReportDate
		}
		if err := s.store.SaveReportConfig(req); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, req)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleSendDailyReport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	sent, err := s.mgr.SendDailyStatusReport(r.Context())
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "sent", "channels": sent})
}

func (s *Server) handleSlots(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	slots, err := s.store.ListSlots()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, slots)
}

func (s *Server) handleCreateVirtualSlot(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req struct {
		Kind string `json:"kind"` // 4g | vowifi
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	sl, err := s.mgr.CreateVirtualSlot(req.Kind)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, sl)
}

func (s *Server) handleSlotAction(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/slots/")
	parts := strings.Split(rest, "/")
	slotID := parts[0]
	action := ""
	if len(parts) > 1 {
		action = strings.Join(parts[1:], "/")
	}

	switch {
	case action == "" && r.Method == http.MethodPatch:
		var req struct {
			Alias       string             `json:"alias"`
			Note        string             `json:"note"`
			PhoneNumber string             `json:"phone_number"`
			Mode        string             `json:"mode"`
			VoWiFi      model.VoWiFiConfig `json:"vowifi"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := s.store.UpdateSlotConfig(slotID, req.Alias, req.Note, req.PhoneNumber, req.Mode, req.VoWiFi); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		sl, _ := s.store.GetSlot(slotID)
		if sl != nil {
			s.Broadcast(model.Event{Type: "slot_update", Payload: sl, Timestamp: time.Now()})
		}
		s.Broadcast(model.Event{Type: "message_update", Payload: map[string]string{"slot_id": slotID}, Timestamp: time.Now()})
		writeJSON(w, http.StatusOK, sl)

	case action == "" && r.Method == http.MethodDelete:
		if err := s.store.DeleteSlot(slotID); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		s.Broadcast(model.Event{Type: "slot_deleted", Payload: map[string]string{"id": slotID}, Timestamp: time.Now()})
		writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})

	case action == "at" && r.Method == http.MethodPost:
		var req struct {
			Command string `json:"command"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Command) == "" {
			writeErr(w, http.StatusBadRequest, "command is required")
			return
		}
		resp, err := s.mgr.ExecAT(slotID, strings.TrimSpace(req.Command))
		if err != nil {
			writeErr(w, http.StatusBadGateway, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"command": req.Command, "response": resp})

	case action == "reset" && r.Method == http.MethodPost:
		resp, err := s.mgr.HardReset(slotID)
		if err != nil {
			writeErr(w, http.StatusBadGateway, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"response": resp})

	case action == "send" && r.Method == http.MethodPost:
		var req struct {
			Recipient string `json:"recipient"`
			Content   string `json:"content"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Recipient) == "" || strings.TrimSpace(req.Content) == "" {
			writeErr(w, http.StatusBadRequest, "recipient and content are required")
			return
		}
		msg, err := s.mgr.SendSMS(slotID, req.Recipient, req.Content)
		if err != nil {
			writeErr(w, http.StatusBadGateway, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, msg)

	case action == "simulate" && r.Method == http.MethodPost:
		var req struct {
			Sender  string `json:"sender"`
			Content string `json:"content"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		msg, err := s.mgr.SimulateIncomingSMS(slotID, req.Sender, req.Content)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, msg)

	case action == "vowifi/probe" && r.Method == http.MethodPost:
		var req struct {
			EPDGHost string `json:"epdg_host"`
			ProxyURL string `json:"proxy_url"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		res := vowifi.ProbeConnectivity(r.Context(), req.EPDGHost, req.ProxyURL)
		writeJSON(w, http.StatusOK, res)

	case action == "vowifi/connect" && r.Method == http.MethodPost:
		if err := s.mgr.ConnectVoWiFi(slotID); err != nil {
			writeErr(w, http.StatusBadGateway, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "connecting"})

	case action == "vowifi/disconnect" && r.Method == http.MethodPost:
		if err := s.mgr.DisconnectVoWiFi(slotID); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "disconnected"})

	case action == "sim-info" && r.Method == http.MethodGet:
		id, err := s.mgr.ReadSIMIdentity(r.Context(), slotID)
		if err != nil {
			writeErr(w, http.StatusBadGateway, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, id)

	default:
		writeErr(w, http.StatusNotFound, "unknown slot action")
	}
}

func (s *Server) handleMessages(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	slotID := r.URL.Query().Get("slot_id")
	q := r.URL.Query().Get("q")
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	msgs, err := s.store.ListMessages(slotID, q, limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, msgs)
}

func (s *Server) handleMarkRead(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req struct {
		SlotID    string `json:"slot_id"`
		MessageID int64  `json:"message_id"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	if req.MessageID > 0 {
		_ = s.store.MarkMessageRead(req.MessageID)
	} else {
		_ = s.store.MarkSlotRead(req.SlotID)
	}
	s.Broadcast(model.Event{Type: "message_update", Payload: map[string]any{"message_id": req.MessageID, "slot_id": req.SlotID}, Timestamp: time.Now()})
	s.Broadcast(model.Event{Type: "slot_update", Payload: map[string]string{"id": req.SlotID}, Timestamp: time.Now()})
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleMessageAction(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/messages/")
	parts := strings.Split(rest, "/")
	if len(parts) == 2 && parts[1] == "read" && r.Method == http.MethodPost {
		id, err := strconv.ParseInt(parts[0], 10, 64)
		if err != nil {
			writeErr(w, http.StatusBadRequest, "invalid message id")
			return
		}
		_ = s.store.MarkMessageRead(id)
		s.Broadcast(model.Event{Type: "message_update", Payload: map[string]int64{"message_id": id}, Timestamp: time.Now()})
		s.Broadcast(model.Event{Type: "slot_update", Payload: map[string]int64{"message_id": id}, Timestamp: time.Now()})
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
		return
	}
	writeErr(w, http.StatusNotFound, "unknown message action")
}

func (s *Server) handleForwarders(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		fws, err := s.store.ListForwarders()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, fws)
	case http.MethodPost:
		var fw model.Forwarder
		if err := json.NewDecoder(r.Body).Decode(&fw); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if fw.ID == "" {
			fw.ID = fmt.Sprintf("fw-%d", time.Now().UnixNano())
		}
		if fw.Name == "" {
			fw.Name = strings.ToUpper(fw.Type) + " Channel"
		}
		if err := s.store.SaveForwarder(fw); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, fw)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleForwarderAction(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/forwarders/")
	parts := strings.Split(rest, "/")
	id := parts[0]
	action := ""
	if len(parts) > 1 {
		action = parts[1]
	}

	switch {
	case action == "" && r.Method == http.MethodDelete:
		if err := s.store.DeleteForwarder(id); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})

	case action == "test" && r.Method == http.MethodPost:
		fws, err := s.store.ListForwarders()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		var target *model.Forwarder
		for i := range fws {
			if fws[i].ID == id {
				target = &fws[i]
				break
			}
		}
		if target == nil {
			writeErr(w, http.StatusNotFound, "forwarder not found")
			return
		}
		testMsg := model.Message{
			SlotID:    "test",
			SlotAlias: "M-SMS 测试槽位",
			Direction: "in",
			Peer:      "M-SMS",
			Content:   "【M-SMS】通道连通性测试成功！您的测试验证码为 886622。",
			OTPCode:   "886622",
			Channel:   "4g",
			Timestamp: time.Now(),
		}
		ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
		defer cancel()
		if err := forwarder.Send(ctx, *target, testMsg); err != nil {
			writeErr(w, http.StatusBadGateway, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "sent"})

	default:
		writeErr(w, http.StatusNotFound, "unknown forwarder action")
	}
}

func (s *Server) handleForwardLogs(w http.ResponseWriter, r *http.Request) {
	logs, err := s.store.ListForwardLogs(60)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, logs)
}

func (s *Server) handleVoWiFiPresets(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, vowifi.Presets)
}

func (s *Server) handlePCSCReaders(w http.ResponseWriter, r *http.Request) {
	readers, err := simauth.ListPCSCReaders()
	errMsg := ""
	if err != nil {
		errMsg = err.Error()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"available": simauth.PCSCAvailable(),
		"readers":   readers,
		"error":     errMsg,
	})
}

func (s *Server) handleWS(w http.ResponseWriter, r *http.Request) {
	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Printf("[ws] upgrade error: %v", err)
		return
	}
	s.wsMu.Lock()
	s.clients[conn] = struct{}{}
	s.wsMu.Unlock()

	defer func() {
		s.wsMu.Lock()
		delete(s.clients, conn)
		s.wsMu.Unlock()
		_ = conn.Close()
	}()

	for {
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
	}
}
