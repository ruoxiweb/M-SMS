package modem

import (
	"bufio"
	"context"
	"fmt"
	"log"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/m-sms/m-sms/internal/forwarder"
	"github.com/m-sms/m-sms/internal/model"
	"github.com/m-sms/m-sms/internal/pdu"
	"github.com/m-sms/m-sms/internal/simauth"
	"github.com/m-sms/m-sms/internal/store"
	"github.com/m-sms/m-sms/internal/vowifi"
	"go.bug.st/serial"
)

type EventFunc func(ev model.Event)

type Manager struct {
	store        *store.Store
	emit         EventFunc
	reassembler  *pdu.Reassembler
	vowifiRunner *vowifi.Runner

	mu            sync.RWMutex
	devices       map[string]*serialDevice // keyed by port path
	bySlot        map[string]*serialDevice // keyed by slot ID
	pcscBySlot    map[string]string        // slot ID -> PC/SC reader name
	pcscSlots     map[string]string        // PC/SC reader name -> slot ID
	vowifiWatches map[string]*vowifiWatch  // per-slot auto-retry & radio failover state

	rootCtx context.Context
	stopCh  chan struct{}
}

type vowifiWatch struct {
	manualStop bool
	retryCount int
	gen        uint64
}

type serialDevice struct {
	portPath   string
	port       serial.Port
	slotID     string
	bridgeInfo string
	wasOnline  bool
	mu         sync.Mutex
	closed     bool
	cancel     context.CancelFunc

	respMu   sync.Mutex
	respCh   chan string
	inCmd    bool
	urcLines chan string
}

func NewManager(st *store.Store, emit EventFunc) *Manager {
	if emit == nil {
		emit = func(model.Event) {}
	}
	return &Manager{
		store:        st,
		emit:         emit,
		reassembler:  pdu.NewReassembler(),
		vowifiRunner: vowifi.NewRunner(),
		devices:       make(map[string]*serialDevice),
		bySlot:        make(map[string]*serialDevice),
		pcscBySlot:    make(map[string]string),
		pcscSlots:     make(map[string]string),
		vowifiWatches: make(map[string]*vowifiWatch),
		rootCtx:       context.Background(),
		stopCh:        make(chan struct{}),
	}
}

func (m *Manager) Start(ctx context.Context) {
	m.rootCtx = ctx
	// Mark any previously stored non-virtual slots offline on startup until rediscovered
	if slots, err := m.store.ListSlots(); err == nil {
		for _, sl := range slots {
			if !sl.Virtual && sl.Status != "offline" {
				sl.Status = "offline"
				_ = m.store.UpsertSlot(sl)
			}
		}
	}

	go m.scanLoop(ctx)
	go m.flushMultipartLoop(ctx)
	go m.dailyReportLoop(ctx)
}

func (m *Manager) Stop() {
	close(m.stopCh)
	m.vowifiRunner.StopAll()
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, dev := range m.devices {
		dev.close()
	}
}

func discoverCandidatePorts() []string {
	var patterns []string
	switch runtime.GOOS {
	case "darwin":
		patterns = []string{"/dev/cu.usbmodem*", "/dev/cu.usbserial*"}
	case "linux":
		patterns = []string{"/dev/ttyUSB*", "/dev/ttyACM*"}
	default:
		ports, err := serial.GetPortsList()
		if err != nil {
			return nil
		}
		sort.Strings(ports)
		return ports
	}
	seen := make(map[string]struct{})
	var out []string
	for _, pat := range patterns {
		matches, _ := filepath.Glob(pat)
		for _, p := range matches {
			if _, ok := seen[p]; !ok {
				seen[p] = struct{}{}
				out = append(out, p)
			}
		}
	}
	sort.Strings(out)
	return out
}

func (m *Manager) scanLoop(ctx context.Context) {
	m.scanOnce(ctx)
	ticker := time.NewTicker(4 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-m.stopCh:
			return
		case <-ticker.C:
			m.scanOnce(ctx)
		}
	}
}

func (m *Manager) scanOnce(ctx context.Context) {
	ports := discoverCandidatePorts()
	present := make(map[string]bool, len(ports))
	for _, p := range ports {
		present[p] = true
	}

	// Disconnect removed ports
	m.mu.Lock()
	var removed []*serialDevice
	for p, dev := range m.devices {
		if !present[p] || dev.closed {
			removed = append(removed, dev)
			delete(m.devices, p)
			if dev.slotID != "" && m.bySlot[dev.slotID] == dev {
				delete(m.bySlot, dev.slotID)
			}
		}
	}
	m.mu.Unlock()

	for _, dev := range removed {
		dev.close()
		if dev.slotID != "" {
			m.markVoWiFiManualStop(dev.slotID)
			m.vowifiRunner.Stop(dev.slotID)
			if sl, err := m.store.GetSlot(dev.slotID); err == nil && sl != nil && !sl.Virtual {
				wasOnline := sl.Status == "online" || sl.Status == "no_sim"
				sl.Status = "offline"
				sl.NetworkType = "Offline"
				sl.SignalPercent = 0
				sl.VoWiFi.IMSState = "idle"
				_ = m.store.UpsertSlot(*sl)
				m.emit(model.Event{Type: "slot_update", Payload: sl, Timestamp: time.Now()})
				if wasOnline {
					go m.notifyDeviceStatus(*sl, false)
				}
			}
		}
	}

	// Connect new ports
	for _, p := range ports {
		m.mu.RLock()
		_, exists := m.devices[p]
		m.mu.RUnlock()
		if exists {
			continue
		}
		go m.attachPort(ctx, p)
	}

	// Scan native PC/SC USB smart card readers (for pure Route A VoWiFi SIMs)
	m.scanPCSC(ctx)
}

func (m *Manager) scanPCSC(ctx context.Context) {
	readers, err := simauth.ListPCSCReaders()
	if err != nil {
		return
	}
	active := make(map[string]bool, len(readers))
	for _, r := range readers {
		if r.CardPresent {
			active[r.Name] = true
		}
	}

	// Mark removed PC/SC readers offline
	m.mu.Lock()
	var removedSlots []string
	for rName, slotID := range m.pcscSlots {
		if !active[rName] {
			delete(m.pcscSlots, rName)
			delete(m.pcscBySlot, slotID)
			removedSlots = append(removedSlots, slotID)
		}
	}
	m.mu.Unlock()

	for _, slotID := range removedSlots {
		m.markVoWiFiManualStop(slotID)
		m.vowifiRunner.Stop(slotID)
		if sl, err := m.store.GetSlot(slotID); err == nil && sl != nil && !sl.Virtual {
			sl.Status = "offline"
			sl.NetworkType = "Card Removed"
			sl.VoWiFi.IMSState = "idle"
			_ = m.store.UpsertSlot(*sl)
			m.emit(model.Event{Type: "slot_update", Payload: sl, Timestamp: time.Now()})
			go m.notifyDeviceStatus(*sl, false)
		}
	}

	// Attach newly inserted cards in PC/SC readers
	for _, r := range readers {
		if !r.CardPresent {
			continue
		}
		m.mu.RLock()
		_, known := m.pcscSlots[r.Name]
		m.mu.RUnlock()
		if known {
			continue
		}
		go m.attachPCSCReader(ctx, r.Name)
	}
}

func (m *Manager) attachPCSCReader(ctx context.Context, readerName string) {
	tr, err := simauth.OpenPCSCReader(readerName)
	if err != nil {
		return
	}
	client := simauth.NewClient(tr)
	id, err := client.ReadIdentity(ctx)
	_ = tr.Close()
	if err != nil || id == nil {
		return
	}

	slotID := "pcsc-" + strings.NewReplacer(" ", "_", "/", "_").Replace(readerName)
	if id.ICCID != "" {
		slotID = "sim-" + id.ICCID
	}

	mccmnc := id.MCC + id.MNC
	slot := model.Slot{
		ID:            slotID,
		ICCID:         id.ICCID,
		IMSI:          id.IMSI,
		Port:          readerName,
		Model:         "PC/SC CCID Reader",
		Firmware:      "Native PCSC.framework",
		Operator:      store.FormatOperatorName(mccmnc),
		MCCMNC:        mccmnc,
		SignalCSQ:     31,
		SignalPercent: 100,
		NetworkType:   "VoWiFi (PC/SC)",
		Mode:          "vowifi",
		Status:        "online",
		VoWiFi: model.VoWiFiConfig{
			Enabled:  true,
			EPDGHost: id.EPDGHost,
			IMSState: "idle",
		},
		LastSeen: time.Now(),
	}

	if existing, err := m.store.GetSlot(slotID); err == nil && existing != nil {
		slot.Alias = existing.Alias
		slot.Note = existing.Note
		slot.PhoneNumber = existing.PhoneNumber
		slot.VoWiFi = existing.VoWiFi
		if slot.VoWiFi.EPDGHost == "" {
			slot.VoWiFi.EPDGHost = id.EPDGHost
		}
		slot.CreatedAt = existing.CreatedAt
	} else {
		slot.Alias = slot.Operator
		if slot.Alias == "" || slot.Alias == "Unknown" {
			slot.Alias = readerName
		}
	}

	m.mu.Lock()
	m.pcscSlots[readerName] = slotID
	m.pcscBySlot[slotID] = readerName
	m.mu.Unlock()

	_ = m.store.UpsertSlot(slot)
	m.emit(model.Event{Type: "slot_update", Payload: slot, Timestamp: time.Now()})
	go m.notifyDeviceStatus(slot, true)
}

// ReadSIMIdentity performs live USIM/ISIM APDU introspection on an AT modem or PC/SC reader slot.
func (m *Manager) ReadSIMIdentity(ctx context.Context, slotID string) (*simauth.SIMIdentity, error) {
	sl, err := m.store.GetSlot(slotID)
	if err != nil || sl == nil {
		return nil, fmt.Errorf("slot not found")
	}
	if sl.Virtual {
		mcc := "310"
		mnc := "260"
		if len(sl.IMSI) >= 6 {
			mcc = sl.IMSI[:3]
			mnc = sl.IMSI[3:6]
		}
		return &simauth.SIMIdentity{
			ICCID:     sl.ICCID,
			IMSI:      sl.IMSI,
			MCC:       mcc,
			MNC:       mnc,
			MNCLength: len(mnc),
			USIMAID:   "A0000000871002FFFFFFFF8907090000",
			ISIMAID:   "A0000000871004FFFFFFFF8907090000",
			IMPI:      fmt.Sprintf("%s@ims.mnc%s.mcc%s.3gppnetwork.org", sl.IMSI, mnc, mcc),
			IMPU:      fmt.Sprintf("sip:%s@ims.mnc%s.mcc%s.3gppnetwork.org", sl.IMSI, mnc, mcc),
			Domain:    fmt.Sprintf("ims.mnc%s.mcc%s.3gppnetwork.org", mnc, mcc),
			EPDGHost:  sl.VoWiFi.EPDGHost,
		}, nil
	}

	tr, err := m.openSIMTransport(slotID)
	if err != nil {
		return nil, err
	}
	defer tr.Close()
	return simauth.NewClient(tr).ReadIdentity(ctx)
}

func (m *Manager) openSIMTransport(slotID string) (simauth.CardTransport, error) {
	m.mu.RLock()
	rName, isPCSC := m.pcscBySlot[slotID]
	dev, isAT := m.bySlot[slotID]
	m.mu.RUnlock()

	if isPCSC {
		return simauth.OpenPCSCReader(rName)
	}
	if isAT {
		return simauth.NewATTransport(func(cmd string) (string, error) {
			return dev.execAT(cmd, 3*time.Second)
		}), nil
	}
	return nil, fmt.Errorf("slot %s has no connected AT modem or PC/SC reader", slotID)
}

// ConnectVoWiFi starts the Route A Software VoWiFi engine (SIM APDU -> ePDG IKEv2/EAP-AKA -> ESP -> IMS SIP).
// When AutoRadioSwitch is enabled, it automatically powers down cellular RF (AT+CFUN=4) once registered,
// retries up to 3 times on unexpected disconnect/failure, and falls back to SMS-only cellular roaming (data disabled).
func (m *Manager) ConnectVoWiFi(slotID string) error {
	m.mu.Lock()
	w := m.vowifiWatches[slotID]
	if w == nil {
		w = &vowifiWatch{}
		m.vowifiWatches[slotID] = w
	}
	w.manualStop = false
	w.retryCount = 0
	w.gen++
	gen := w.gen
	m.mu.Unlock()

	return m.startVoWiFiAttempt(slotID, gen)
}

func (m *Manager) markVoWiFiManualStop(slotID string) {
	m.mu.Lock()
	if w, ok := m.vowifiWatches[slotID]; ok {
		w.manualStop = true
		w.gen++
	}
	m.mu.Unlock()
}

func (m *Manager) startVoWiFiAttempt(slotID string, gen uint64) error {
	sl, err := m.store.GetSlot(slotID)
	if err != nil || sl == nil {
		return fmt.Errorf("slot not found")
	}

	if sl.Virtual {
		sl.VoWiFi.Enabled = true
		sl.VoWiFi.IMSState = "registered"
		sl.VoWiFi.LastError = ""
		sl.VoWiFi.CellularFallback = false
		sl.VoWiFi.RetryCount = 0
		_ = m.store.UpsertSlot(*sl)
		m.emit(model.Event{Type: "slot_update", Payload: sl, Timestamp: time.Now()})
		m.emit(model.Event{
			Type:      "at_log",
			Payload:   map[string]string{"slot_id": slotID, "dir": "rx", "line": "[VoWiFi] Virtual ePDG + IMS SIP registered (demo slot)"},
			Timestamp: time.Now(),
		})
		return nil
	}

	tr, err := m.openSIMTransport(slotID)
	if err != nil {
		return err
	}
	client := simauth.NewClient(tr)

	return m.vowifiRunner.Start(
		m.rootCtx,
		slotID,
		client,
		sl.VoWiFi.EPDGHost,
		sl.VoWiFi.ProxyURL,
		vowifi.SessionCallbacks{
			OnState: func(state, errMsg string) {
				if state == "idle" || state == "error" {
					_ = tr.Close()
				}
				cur, err := m.store.GetSlot(slotID)
				if err != nil || cur == nil {
					return
				}
				cur.VoWiFi.Enabled = true
				cur.VoWiFi.IMSState = state
				cur.VoWiFi.LastError = errMsg

				if state == "registered" {
					cur.VoWiFi.CellularFallback = false
					cur.VoWiFi.RetryCount = 0
					m.mu.Lock()
					if w := m.vowifiWatches[slotID]; w != nil && w.gen == gen {
						w.retryCount = 0
					}
					_, isAT := m.bySlot[slotID]
					m.mu.Unlock()

					if cur.VoWiFi.AutoRadioSwitch && isAT {
						cur.NetworkType = "VoWiFi (蜂窝已关)"
						go m.disableCellularRadio(slotID)
					} else {
						cur.NetworkType = "VoWiFi (IMS OK)"
					}
				}

				_ = m.store.UpsertSlot(*cur)
				m.emit(model.Event{Type: "slot_update", Payload: cur, Timestamp: time.Now()})

				if state == "error" {
					go m.handleVoWiFiFailure(slotID, gen, errMsg)
				}
			},
			OnLog: func(line string) {
				m.emit(model.Event{
					Type:      "at_log",
					Payload:   map[string]string{"slot_id": slotID, "dir": "rx", "line": line},
					Timestamp: time.Now(),
				})
			},
			OnSMS: func(fullPDUHex string) {
				m.handleIncomingPDU(slotID, fullPDUHex, "vowifi")
			},
			OnPhoneNumber: func(phone string) {
				if phone == "" {
					return
				}
				if cur, err := m.store.GetSlot(slotID); err == nil && cur != nil {
					if strings.TrimSpace(cur.PhoneNumber) == "" {
						cur.PhoneNumber = phone
						_ = m.store.UpsertSlot(*cur)
						m.emit(model.Event{Type: "slot_update", Payload: cur, Timestamp: time.Now()})
						m.emit(model.Event{
							Type:      "at_log",
							Payload:   map[string]string{"slot_id": slotID, "dir": "rx", "line": "[VoWiFi] 已从 IMS 自动回填本机号码: " + phone},
							Timestamp: time.Now(),
						})
					}
				}
			},
		},
	)
}

func (m *Manager) emitATLog(slotID, line string) {
	m.emit(model.Event{
		Type:      "at_log",
		Payload:   map[string]string{"slot_id": slotID, "dir": "rx", "line": line},
		Timestamp: time.Now(),
	})
}

func (m *Manager) disableCellularRadio(slotID string) {
	m.mu.RLock()
	dev, ok := m.bySlot[slotID]
	m.mu.RUnlock()
	if !ok {
		return
	}
	if resp, err := dev.execAT("AT+CFUN=4", 2500*time.Millisecond); err == nil {
		m.emitATLog(slotID, "[VoWiFi] 智能射频：VoWiFi 注册正常，已自动关闭蜂窝射频 (AT+CFUN=4 -> "+strings.TrimSpace(resp)+")")
	} else {
		m.emitATLog(slotID, fmt.Sprintf("[VoWiFi] 智能射频：关闭蜂窝射频失败: %v", err))
	}
}

func (m *Manager) restoreCellularRoamingNoData(slotID string) {
	m.mu.RLock()
	dev, ok := m.bySlot[slotID]
	m.mu.RUnlock()
	if !ok {
		return
	}
	m.emitATLog(slotID, "[VoWiFi] 智能射频：正在关闭移动数据上下文并恢复蜂窝漫游 (仅短信，不漫游数据)...")
	// Explicitly disable packet data sessions & automatic PDP activation before restoring RF
	_, _ = dev.execAT("AT+CGACT=0,1", 1500*time.Millisecond)
	_, _ = dev.execAT("AT+CGAUTO=0", 1000*time.Millisecond)
	_, _ = dev.execAT("AT+MDIALUP=0,1", 1000*time.Millisecond)
	resp, err := dev.execAT("AT+CFUN=1", 3000*time.Millisecond)
	if err != nil {
		m.emitATLog(slotID, fmt.Sprintf("[VoWiFi] 恢复蜂窝射频失败: %v", err))
		return
	}
	time.Sleep(1500 * time.Millisecond)
	_, _ = dev.execAT("AT+CGACT=0,1", 1200*time.Millisecond)
	_, _ = dev.execAT("AT+CMGF=0", 1000*time.Millisecond)
	_, _ = dev.execAT("AT+CNMI=2,1,0,0,0", 1000*time.Millisecond)
	m.emitATLog(slotID, "[VoWiFi] 已恢复蜂窝漫游待机（AT+CFUN=1 -> "+strings.TrimSpace(resp)+"，数据连接已关闭）")
}

func (m *Manager) handleVoWiFiFailure(slotID string, gen uint64, errMsg string) {
	cur, err := m.store.GetSlot(slotID)
	if err != nil || cur == nil || !cur.VoWiFi.AutoRadioSwitch {
		return
	}

	m.mu.Lock()
	w := m.vowifiWatches[slotID]
	_, isAT := m.bySlot[slotID]
	_, isPCSC := m.pcscBySlot[slotID]
	if w == nil || w.manualStop || w.gen != gen || (!isAT && !isPCSC) {
		m.mu.Unlock()
		return
	}
	w.retryCount++
	attempt := w.retryCount
	m.mu.Unlock()

	if attempt <= 3 {
		cur.VoWiFi.RetryCount = attempt
		_ = m.store.UpsertSlot(*cur)
		m.emit(model.Event{Type: "slot_update", Payload: cur, Timestamp: time.Now()})
		backoff := time.Duration(attempt*5) * time.Second
		m.emitATLog(slotID, fmt.Sprintf("[VoWiFi] 通道异常 (%s)，%ds 后自动第 %d/3 次重连...", errMsg, int(backoff.Seconds()), attempt))

		select {
		case <-time.After(backoff):
		case <-m.stopCh:
			return
		case <-m.rootCtx.Done():
			return
		}

		// Re-check watch generation and manualStop before retrying
		m.mu.RLock()
		w2 := m.vowifiWatches[slotID]
		cancelled := w2 == nil || w2.manualStop || w2.gen != gen
		m.mu.RUnlock()
		if cancelled {
			return
		}
		if err := m.startVoWiFiAttempt(slotID, gen); err != nil {
			m.emitATLog(slotID, fmt.Sprintf("[VoWiFi] 第 %d/3 次重连启动失败: %v", attempt, err))
			go m.handleVoWiFiFailure(slotID, gen, err.Error())
		}
		return
	}

	// All 3 retries failed -> fallback to cellular roaming (no mobile data) on AT modem slots
	m.emitATLog(slotID, "[VoWiFi] 连续重试 3 次均失败，触发蜂窝漫游兜底（已禁用移动数据漫游）")
	if isAT {
		m.restoreCellularRoamingNoData(slotID)
	}
	if fresh, err := m.store.GetSlot(slotID); err == nil && fresh != nil {
		fresh.VoWiFi.CellularFallback = isAT
		fresh.VoWiFi.RetryCount = 3
		if isAT {
			fresh.NetworkType = "蜂窝漫游兜底 (无数据)"
		}
		_ = m.store.UpsertSlot(*fresh)
		m.emit(model.Event{Type: "slot_update", Payload: fresh, Timestamp: time.Now()})
		m.notifyVoWiFiFallback(*fresh, errMsg)
	}
}

// DisconnectVoWiFi stops an active Route A VoWiFi tunnel on a slot.
func (m *Manager) DisconnectVoWiFi(slotID string) error {
	m.markVoWiFiManualStop(slotID)
	m.vowifiRunner.Stop(slotID)
	if cur, err := m.store.GetSlot(slotID); err == nil && cur != nil {
		cur.VoWiFi.IMSState = "idle"
		cur.VoWiFi.LastError = ""
		cur.VoWiFi.RetryCount = 0
		_ = m.store.UpsertSlot(*cur)
		m.emit(model.Event{Type: "slot_update", Payload: cur, Timestamp: time.Now()})
	}
	return nil
}

func (m *Manager) attachPort(parentCtx context.Context, portPath string) {
	mode := &serial.Mode{BaudRate: 115200, DataBits: 8, Parity: serial.NoParity, StopBits: serial.OneStopBit}
	sp, err := serial.Open(portPath, mode)
	if err != nil {
		return
	}
	_ = sp.SetReadTimeout(250 * time.Millisecond)

	devCtx, cancel := context.WithCancel(parentCtx)
	dev := &serialDevice{
		portPath: portPath,
		port:     sp,
		cancel:   cancel,
		respCh:   make(chan string, 128),
		urcLines: make(chan string, 128),
	}

	m.mu.Lock()
	if _, exists := m.devices[portPath]; exists {
		m.mu.Unlock()
		dev.close()
		return
	}
	m.devices[portPath] = dev
	m.mu.Unlock()

	go dev.readLoop(devCtx)

	// Probe whether this serial port is an AT modem / M-SMS bridge
	bridgeResp, _ := dev.execAT("AT#MSMS_INFO", 800*time.Millisecond)
	if strings.Contains(bridgeResp, "+MSMS:") {
		for _, line := range strings.Split(bridgeResp, "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "+MSMS:") {
				dev.bridgeInfo = strings.TrimSpace(strings.TrimPrefix(line, "+MSMS:"))
			}
		}
	}
	atResp, atErr := dev.execAT("AT", 1200*time.Millisecond)
	if atErr != nil && dev.bridgeInfo == "" {
		// Not an AT modem or M-SMS bridge; release port cleanly
		m.detachDevice(dev)
		return
	}
	// If ESP32 bridge answered but ML307 modem is still cold-booting, wait up to ~4.5s before falling back to port-*
	if !strings.Contains(atResp, "OK") && dev.bridgeInfo != "" {
		for i := 0; i < 3; i++ {
			time.Sleep(1500 * time.Millisecond)
			if r, err := dev.execAT("AT", 1000*time.Millisecond); err == nil && strings.Contains(r, "OK") {
				atResp = r
				break
			}
		}
	}

	_, _ = dev.execAT("ATE0", 600*time.Millisecond)

	slot := m.pollDeviceStatus(dev, bridgeResp, atResp)
	dev.slotID = slot.ID
	dev.wasOnline = (slot.Status == "online")

	m.mu.Lock()
	m.bySlot[slot.ID] = dev
	m.mu.Unlock()

	if err := m.store.UpsertSlot(slot); err != nil {
		log.Printf("[modem] upsert slot %s error: %v", slot.ID, err)
	}
	m.emit(model.Event{Type: "slot_update", Payload: slot, Timestamp: time.Now()})

	// Configure SMS PDU mode + URC if SIM ready
	if slot.Status == "online" {
		m.onHardwareSlotOnline(dev, slot)
	}

	// Start per-device URC & periodic status polling loop
	go m.deviceLoop(devCtx, dev)
}

func (m *Manager) onHardwareSlotOnline(dev *serialDevice, slot model.Slot) {
	_, _ = dev.execAT("AT+CMGF=0", 800*time.Millisecond)
	_, _ = dev.execAT("AT+CNMI=2,1,0,0,0", 800*time.Millisecond)
	m.syncStoredSMS(dev, slot)
	go m.notifyDeviceStatus(slot, true)

	// Auto-connect VoWiFi when slot has AutoRadioSwitch enabled
	if slot.VoWiFi.Enabled && slot.VoWiFi.AutoRadioSwitch &&
		(slot.Mode == "vowifi" || slot.Mode == "dual") &&
		slot.VoWiFi.IMSState != "registered" && slot.VoWiFi.IMSState != "authenticating" {
		go func(id string) {
			time.Sleep(2 * time.Second)
			_ = m.ConnectVoWiFi(id)
		}(slot.ID)
	}
}

func (m *Manager) detachDevice(dev *serialDevice) {
	dev.close()
	m.mu.Lock()
	if cur, ok := m.devices[dev.portPath]; ok && cur == dev {
		delete(m.devices, dev.portPath)
	}
	if dev.slotID != "" && m.bySlot[dev.slotID] == dev {
		delete(m.bySlot, dev.slotID)
	}
	m.mu.Unlock()
}

func (m *Manager) deviceLoop(ctx context.Context, dev *serialDevice) {
	statusTicker := time.NewTicker(15 * time.Second)
	smsTicker := time.NewTicker(25 * time.Second)
	defer statusTicker.Stop()
	defer smsTicker.Stop()

	// Fast boot poll: ESP32 bridge answers immediately while ML307 modem needs ~3-4s to cold boot
	var bootTimer <-chan time.Time
	if !dev.wasOnline {
		t := time.NewTimer(4 * time.Second)
		defer t.Stop()
		bootTimer = t.C
	}

	pollNow := func() {
		if dev.closed {
			return
		}
		sl, _ := m.store.GetSlot(dev.slotID)
		bridgeInfo := dev.bridgeInfo
		if bridgeInfo == "" && sl != nil {
			bridgeInfo = sl.BridgeInfo
		}
		atResp, _ := dev.execAT("AT", 1000*time.Millisecond)
		updated := m.pollDeviceStatus(dev, bridgeInfo, atResp)
		if updated.ID != dev.slotID && updated.ICCID != "" {
			oldID := dev.slotID
			m.mu.Lock()
			delete(m.bySlot, oldID)
			dev.slotID = updated.ID
			m.bySlot[updated.ID] = dev
			m.mu.Unlock()
			if strings.HasPrefix(oldID, "port-") {
				_ = m.store.DeleteSlot(oldID)
				m.emit(model.Event{Type: "slot_deleted", Payload: map[string]string{"id": oldID}, Timestamp: time.Now()})
			}
		}
		_ = m.store.UpsertSlot(updated)
		m.emit(model.Event{Type: "slot_update", Payload: updated, Timestamp: time.Now()})

		isOnlineNow := updated.Status == "online"
		if !dev.wasOnline && isOnlineNow {
			dev.wasOnline = true
			m.onHardwareSlotOnline(dev, updated)
		} else if dev.wasOnline && !isOnlineNow {
			dev.wasOnline = false
			go m.notifyDeviceStatus(updated, false)
		}
	}

	expectCMTPDU := false
	for {
		select {
		case <-ctx.Done():
			return
		case line, ok := <-dev.urcLines:
			if !ok {
				return
			}
			m.emit(model.Event{
				Type: "at_log",
				Payload: map[string]string{
					"slot_id": dev.slotID,
					"dir":     "rx",
					"line":    line,
				},
				Timestamp: time.Now(),
			})
			if expectCMTPDU {
				expectCMTPDU = false
				m.handleIncomingPDU(dev.slotID, line, "4g")
			} else if strings.HasPrefix(line, "+CMT:") {
				expectCMTPDU = true
			} else if strings.HasPrefix(line, "+CMTI:") {
				if sl, err := m.store.GetSlot(dev.slotID); err == nil && sl != nil {
					m.syncStoredSMS(dev, *sl)
				}
			}
		case <-bootTimer:
			bootTimer = nil
			pollNow()
		case <-statusTicker.C:
			pollNow()
		case <-smsTicker.C:
			if dev.closed {
				return
			}
			if sl, err := m.store.GetSlot(dev.slotID); err == nil && sl != nil && sl.Status == "online" {
				m.syncStoredSMS(dev, *sl)
			}
		}
	}
}

func (m *Manager) pollDeviceStatus(dev *serialDevice, bridgeResp, atResp string) model.Slot {
	slot := model.Slot{
		Port:      dev.portPath,
		Status:    "connecting",
		Mode:      "4g",
		SignalCSQ: 99,
		LastSeen:  time.Now(),
	}
	if strings.Contains(bridgeResp, "+MSMS:") {
		for _, line := range strings.Split(bridgeResp, "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "+MSMS:") {
				slot.BridgeInfo = strings.TrimSpace(strings.TrimPrefix(line, "+MSMS:"))
			}
		}
	} else if dev.bridgeInfo != "" {
		slot.BridgeInfo = dev.bridgeInfo
	}

	if strings.Contains(atResp, "OK") {
		if ati, err := dev.execAT("ATI", 1000*time.Millisecond); err == nil {
			lines := cleanATLines(ati)
			if len(lines) >= 2 {
				slot.Model = lines[1]
			} else if len(lines) == 1 {
				slot.Model = lines[0]
			}
			if len(lines) >= 3 {
				slot.Firmware = lines[2]
			}
		}
		if cpin, err := dev.execAT("AT+CPIN?", 1000*time.Millisecond); err == nil && strings.Contains(cpin, "READY") {
			slot.Status = "online"
			// Read ICCID (try AT+MCCID then AT+ICCID then AT+CCID)
			for _, cmd := range []string{"AT+MCCID", "AT+ICCID", "AT+CCID"} {
				if r, err := dev.execAT(cmd, 800*time.Millisecond); err == nil {
					if id := extractDigits(r, 18, 22); id != "" {
						slot.ICCID = id
						break
					}
				}
			}
			if r, err := dev.execAT("AT+CIMI", 800*time.Millisecond); err == nil {
				slot.IMSI = extractDigits(r, 14, 16)
			}
			if r, err := dev.execAT("AT+CSQ", 800*time.Millisecond); err == nil {
				slot.SignalCSQ, slot.SignalPercent = parseCSQ(r)
			}
			if r, err := dev.execAT("AT+COPS?", 1000*time.Millisecond); err == nil {
				slot.MCCMNC = parseCOPS(r)
				if slot.MCCMNC == "" && len(slot.IMSI) >= 5 {
					slot.MCCMNC = slot.IMSI[:5]
				}
				slot.Operator = store.FormatOperatorName(slot.MCCMNC)
			}
			if r, err := dev.execAT("AT+CEREG?", 800*time.Millisecond); err == nil {
				if strings.Contains(r, ",1") || strings.Contains(r, ",5") {
					slot.NetworkType = "4G LTE"
				} else {
					slot.NetworkType = "Searching"
				}
			}
			if r, err := dev.execAT("AT+CAVIMS?", 800*time.Millisecond); err == nil && strings.Contains(r, ": 1") {
				slot.VoLTEEnabled = true
			}
			if r, err := dev.execAT("AT+CIREG?", 800*time.Millisecond); err == nil && strings.Contains(r, ",1,") {
				slot.IMSRegistered = true
				slot.VoLTEEnabled = true
			}
		} else {
			slot.Status = "no_sim"
			slot.NetworkType = "No SIM"
		}
	} else {
		slot.Status = "offline"
		slot.NetworkType = "Modem No Reply"
		if slot.Model == "" && slot.BridgeInfo != "" {
			slot.Model = "ESP32 Bridge (Modem Sleeping)"
		}
	}

	// Determine persistent Slot ID (ICCID preferred, fallback to port base name)
	if slot.ICCID != "" {
		slot.ID = "sim-" + slot.ICCID
	} else {
		base := filepath.Base(dev.portPath)
		base = strings.NewReplacer(".", "_", "/", "_").Replace(base)
		slot.ID = "port-" + base
	}

	// Preserve user-configured alias/mode/vowifi if slot already exists in DB
	if existing, err := m.store.GetSlot(slot.ID); err == nil && existing != nil {
		slot.Alias = existing.Alias
		slot.Note = existing.Note
		slot.PhoneNumber = existing.PhoneNumber
		slot.Mode = existing.Mode
		slot.VoWiFi = existing.VoWiFi
		slot.CreatedAt = existing.CreatedAt
		// Keep accurate network status display when cellular RF is off for pure VoWiFi or in fallback roaming
		if slot.VoWiFi.IMSState == "registered" {
			if slot.VoWiFi.AutoRadioSwitch && slot.NetworkType == "Searching" {
				slot.NetworkType = "VoWiFi (蜂窝已关)"
			} else if slot.NetworkType == "Searching" {
				slot.NetworkType = "VoWiFi (IMS OK)"
			}
		} else if slot.VoWiFi.CellularFallback && slot.NetworkType == "4G LTE" {
			slot.NetworkType = "蜂窝漫游兜底 (无数据)"
		}
	} else {
		if slot.Operator != "" && slot.Operator != "Unknown" {
			slot.Alias = slot.Operator
		} else if slot.Model != "" {
			slot.Alias = slot.Model
		} else {
			slot.Alias = filepath.Base(dev.portPath)
		}
		if len(slot.IMSI) >= 6 && !strings.HasPrefix(slot.IMSI, "460") {
			slot.Mode = "vowifi"
			slot.VoWiFi.Enabled = true
			slot.VoWiFi.AutoRadioSwitch = true
			slot.VoWiFi.EPDGHost = vowifi.DeriveEPDGHost(slot.IMSI[:3], slot.IMSI[3:6])
			slot.VoWiFi.IMSState = "idle"
			if homeOp := store.FormatOperatorName(slot.IMSI[:6]); homeOp != "" && homeOp != "Unknown" && homeOp != slot.IMSI[:6] {
				slot.Alias = homeOp
			} else if homeOp5 := store.FormatOperatorName(slot.IMSI[:5]); homeOp5 != "" && homeOp5 != "Unknown" && homeOp5 != slot.IMSI[:5] {
				slot.Alias = homeOp5
			}
		}
	}

	return slot
}

func (m *Manager) syncStoredSMS(dev *serialDevice, slot model.Slot) {
	resp, err := dev.execAT("AT+CMGL=4", 3500*time.Millisecond)
	if err != nil || !strings.Contains(resp, "+CMGL:") {
		return
	}
	lines := strings.Split(resp, "\n")
	var indices []int
	for i := 0; i < len(lines); i++ {
		line := strings.TrimSpace(lines[i])
		if strings.HasPrefix(line, "+CMGL:") && i+1 < len(lines) {
			idx := parseCMGLIndex(line)
			pduHex := strings.TrimSpace(lines[i+1])
			if pduHex != "" && !strings.HasPrefix(pduHex, "+") && pduHex != "OK" {
				m.handleIncomingPDU(slot.ID, pduHex, "4g")
				if idx >= 0 {
					indices = append(indices, idx)
				}
			}
			i++
		}
	}
	// Delete read messages from SIM storage so 50-slot SIM buffer never overflows
	for _, idx := range indices {
		_, _ = dev.execAT(fmt.Sprintf("AT+CMGD=%d", idx), 1000*time.Millisecond)
	}
}

func (m *Manager) handleIncomingPDU(slotID, pduHex, channel string) {
	decoded, err := pdu.Decode(pduHex)
	if err != nil {
		log.Printf("[pdu] decode error on %s: %v", slotID, err)
		return
	}
	assembled, ready := m.reassembler.Add(slotID, decoded)
	if !ready {
		return
	}
	m.recordAndForwardSMS(slotID, assembled.Sender, assembled.Text, channel, assembled.Encoding, assembled.Timestamp)
}

func (m *Manager) flushMultipartLoop(ctx context.Context) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-m.stopCh:
			return
		case <-ticker.C:
			for _, item := range m.reassembler.FlushExpired(45 * time.Second) {
				m.recordAndForwardSMS(item.SlotID, item.SMS.Sender, item.SMS.Text, "4g", item.SMS.Encoding, item.SMS.Timestamp)
			}
		}
	}
}

func (m *Manager) recordAndForwardSMS(slotID, sender, content, channel, encoding string, ts time.Time) model.Message {
	alias := slotID
	if sl, err := m.store.GetSlot(slotID); err == nil && sl != nil && sl.Alias != "" {
		alias = sl.Alias
	}
	msg := model.Message{
		SlotID:        slotID,
		SlotAlias:     alias,
		Direction:     "in",
		Peer:          sender,
		Content:       content,
		OTPCode:       pdu.ExtractOTP(content),
		Channel:       channel,
		Encoding:      encoding,
		Timestamp:     ts,
		ForwardStatus: "none",
		IsRead:        false,
	}
	id, err := m.store.InsertMessage(msg)
	if err != nil {
		log.Printf("[store] insert sms error: %v", err)
		return msg
	}
	msg.ID = id
	m.emit(model.Event{Type: "message_new", Payload: msg, Timestamp: time.Now()})
	if sl, err := m.store.GetSlot(slotID); err == nil && sl != nil {
		if slots, err := m.store.ListSlots(); err == nil {
			for _, s := range slots {
				if s.ID == slotID {
					m.emit(model.Event{Type: "slot_update", Payload: s, Timestamp: time.Now()})
					break
				}
			}
		}
	}

	go m.dispatchForwarders(msg)
	return msg
}

func (m *Manager) dispatchForwarders(msg model.Message) {
	fws, err := m.store.ListForwarders()
	if err != nil {
		return
	}
	matched := 0
	okCount := 0
	for _, fw := range fws {
		if !forwarder.Match(fw, msg) {
			continue
		}
		matched++
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		err := forwarder.Send(ctx, fw, msg)
		cancel()

		logEntry := model.ForwardLog{
			MessageID:     msg.ID,
			ForwarderID:   fw.ID,
			ForwarderName: fw.Name,
			Status:        "ok",
			Timestamp:     time.Now(),
		}
		if err != nil {
			logEntry.Status = "error"
			logEntry.Error = err.Error()
		} else {
			okCount++
		}
		logEntry.ID, _ = m.store.InsertForwardLog(logEntry)
		m.emit(model.Event{Type: "forward_log", Payload: logEntry, Timestamp: time.Now()})
	}

	if matched > 0 {
		status := "failed"
		if okCount == matched {
			status = "sent"
		} else if okCount > 0 {
			status = "partial"
		}
		_ = m.store.UpdateMessageForwardStatus(msg.ID, status)
		msg.ForwardStatus = status
		m.emit(model.Event{Type: "message_update", Payload: msg, Timestamp: time.Now()})
	}
}

// ExecAT sends an interactive AT command to a connected hardware slot.
func (m *Manager) ExecAT(slotID, cmd string) (string, error) {
	m.mu.RLock()
	dev, ok := m.bySlot[slotID]
	m.mu.RUnlock()
	if !ok {
		// Check if it's a virtual slot
		if sl, err := m.store.GetSlot(slotID); err == nil && sl != nil && sl.Virtual {
			return mockATResponse(*sl, cmd), nil
		}
		return "", fmt.Errorf("device for slot %s is not connected", slotID)
	}
	m.emit(model.Event{
		Type:      "at_log",
		Payload:   map[string]string{"slot_id": slotID, "dir": "tx", "line": cmd},
		Timestamp: time.Now(),
	})
	resp, err := dev.execAT(cmd, 3*time.Second)
	m.emit(model.Event{
		Type:      "at_log",
		Payload:   map[string]string{"slot_id": slotID, "dir": "rx", "line": resp},
		Timestamp: time.Now(),
	})
	return resp, err
}

// HardReset triggers AT#MSMS_HARD_RESET on ESP32 bridge boards or AT+CFUN=1,1 on standard modems.
func (m *Manager) HardReset(slotID string) (string, error) {
	sl, err := m.store.GetSlot(slotID)
	if err != nil || sl == nil {
		return "", fmt.Errorf("slot not found")
	}
	if sl.Virtual {
		return "+MSMS: virtual_slot_restarted\r\nOK", nil
	}
	m.mu.RLock()
	dev := m.bySlot[slotID]
	m.mu.RUnlock()
	cmd := "AT+CFUN=1,1"
	if sl.BridgeInfo != "" || (dev != nil && dev.bridgeInfo != "") {
		cmd = "AT#MSMS_HARD_RESET"
	}
	return m.ExecAT(slotID, cmd)
}

// SendSMS sends an outgoing SMS from a real hardware slot or virtual slot.
func (m *Manager) SendSMS(slotID, recipient, text string) (*model.Message, error) {
	sl, err := m.store.GetSlot(slotID)
	if err != nil || sl == nil {
		return nil, fmt.Errorf("slot not found")
	}

	channel := "4g"
	if sl.Virtual {
		channel = "virtual"
		if sl.Mode == "vowifi" {
			channel = "vowifi"
		}
	} else {
		m.mu.RLock()
		dev, ok := m.bySlot[slotID]
		m.mu.RUnlock()
		if !ok {
			return nil, fmt.Errorf("hardware slot %s is offline", slotID)
		}
		pduHex, tpduLen, err := pdu.EncodeSubmit(recipient, text)
		if err != nil {
			return nil, err
		}
		if _, err := dev.execAT("AT+CMGF=0", 1000*time.Millisecond); err != nil {
			return nil, err
		}
		if err := dev.sendPDUSubmit(tpduLen, pduHex); err != nil {
			return nil, err
		}
	}

	msg := model.Message{
		SlotID:        slotID,
		SlotAlias:     sl.Alias,
		Direction:     "out",
		Peer:          recipient,
		Content:       text,
		Channel:       channel,
		Encoding:      "UCS2",
		Timestamp:     time.Now(),
		ForwardStatus: "none",
		IsRead:        true,
	}
	msg.ID, err = m.store.InsertMessage(msg)
	if err != nil {
		return nil, err
	}
	m.emit(model.Event{Type: "message_new", Payload: msg, Timestamp: time.Now()})
	return &msg, nil
}

// CreateVirtualSlot creates a realistic simulated 4G or overseas VoWiFi slot for testing 1-to-N UI & forwarders.
func (m *Manager) CreateVirtualSlot(kind string) (*model.Slot, error) {
	now := time.Now()
	suffix := fmt.Sprintf("%04d", now.UnixNano()%10000)
	var sl model.Slot
	if kind == "vowifi" {
		sl = model.Slot{
			ID:            "virt-us-" + suffix,
			ICCID:         "890126088234" + suffix + "9901",
			IMSI:          "31026099123" + suffix,
			PhoneNumber:   "+1 (415) 555-" + suffix,
			Alias:         "Ultra Mobile 美卡 #" + suffix[2:],
			Port:          "PC/SC Virtual Reader",
			Model:         "PC/SC CCID + Software VoWiFi",
			Firmware:      "M-SMS VoWiFi Stack",
			Operator:      "T-Mobile / Ultra US",
			MCCMNC:        "310260",
			SignalCSQ:     31,
			SignalPercent: 100,
			NetworkType:   "VoWiFi (ePDG)",
			Mode:          "vowifi",
			Status:        "virtual",
			Virtual:       true,
			VoWiFi: model.VoWiFiConfig{
				Enabled:       true,
				CarrierPreset: "us-tmobile",
				EPDGHost:      "epdg.epc.mnc260.mcc310.pub.3gppnetwork.org",
				ProxyURL:      "socks5://127.0.0.1:7890",
				IMSState:      "registered",
			},
			LastSeen:  now,
			CreatedAt: now,
		}
	} else {
		sl = model.Slot{
			ID:            "virt-cn-" + suffix,
			ICCID:         "898601268010" + suffix + "5474",
			IMSI:          "46001478602" + suffix,
			PhoneNumber:   "186-0000-" + suffix,
			Alias:         "中国联通主卡 #" + suffix[2:],
			Port:          "/dev/cu.usbmodem-virt" + suffix[2:],
			Model:         "ML307A-DSLN",
			Firmware:      "ML307A-DSLN-MTSH1S00",
			BridgeInfo:    "bridge=esp32c3,ver=1.0.1,rx=4,tx=3,en=5",
			Operator:      "中国联通",
			MCCMNC:        "46001",
			SignalCSQ:     24,
			SignalPercent: 77,
			NetworkType:   "4G LTE",
			VoLTEEnabled:  true,
			IMSRegistered: true,
			Mode:          "4g",
			Status:        "virtual",
			Virtual:       true,
			LastSeen:      now,
			CreatedAt:     now,
		}
	}
	if err := m.store.UpsertSlot(sl); err != nil {
		return nil, err
	}
	m.emit(model.Event{Type: "slot_update", Payload: sl, Timestamp: time.Now()})
	return &sl, nil
}

// SimulateIncomingSMS injects a test SMS into a slot to verify OTP extraction & real forwarding channels.
func (m *Manager) SimulateIncomingSMS(slotID, sender, content string) (*model.Message, error) {
	sl, err := m.store.GetSlot(slotID)
	if err != nil || sl == nil {
		return nil, fmt.Errorf("slot not found")
	}
	ch := "4g"
	if sl.Mode == "vowifi" {
		ch = "vowifi"
	}
	if sender == "" {
		if ch == "vowifi" {
			sender = "+18005550199"
		} else {
			sender = "106900861234"
		}
	}
	if content == "" {
		if ch == "vowifi" {
			content = "Your Apple ID verification code is: 482910. Do not share this code with anyone."
		} else {
			content = "【M-SMS测试】您的动态验证码为 659284，5分钟内有效，请勿泄露给他人。"
		}
	}
	msg := m.recordAndForwardSMS(slotID, sender, content, ch, "UCS2", time.Now())
	return &msg, nil
}

// ---- Low-level serial device helpers ----

func (d *serialDevice) close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return
	}
	d.closed = true
	if d.cancel != nil {
		d.cancel()
	}
	if d.port != nil {
		_ = d.port.Close()
	}
}

func (d *serialDevice) readLoop(ctx context.Context) {
	scanner := bufio.NewScanner(d.port)
	buf := make([]byte, 0, 4096)
	scanner.Buffer(buf, 32768)
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		if !scanner.Scan() {
			if ctx.Err() != nil || d.closed {
				return
			}
			// Read timeout returns EOF/nil err depending on driver; brief pause and retry if still open
			if err := scanner.Err(); err != nil && !strings.Contains(strings.ToLower(err.Error()), "timeout") {
				d.close()
				return
			}
			time.Sleep(50 * time.Millisecond)
			scanner = bufio.NewScanner(d.port)
			scanner.Buffer(buf, 32768)
			continue
		}
		line := strings.TrimRight(scanner.Text(), "\r\n")
		if line == "" {
			continue
		}
		d.respMu.Lock()
		inCmd := d.inCmd
		d.respMu.Unlock()
		if inCmd {
			select {
			case d.respCh <- line:
			default:
			}
		} else {
			select {
			case d.urcLines <- line:
			default:
			}
		}
	}
}

func (d *serialDevice) execAT(cmd string, timeout time.Duration) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return "", fmt.Errorf("port closed")
	}

	// Drain stale responses
	for len(d.respCh) > 0 {
		<-d.respCh
	}

	d.respMu.Lock()
	d.inCmd = true
	d.respMu.Unlock()
	defer func() {
		d.respMu.Lock()
		d.inCmd = false
		d.respMu.Unlock()
	}()

	if _, err := d.port.Write([]byte(cmd + "\r\n")); err != nil {
		return "", err
	}

	var lines []string
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		select {
		case line := <-d.respCh:
			if strings.TrimSpace(line) == strings.TrimSpace(cmd) {
				continue // skip echo
			}
			lines = append(lines, line)
			trimmed := strings.TrimSpace(line)
			if trimmed == "OK" || trimmed == "ERROR" ||
				strings.HasPrefix(trimmed, "+CME ERROR") ||
				strings.HasPrefix(trimmed, "+CMS ERROR") {
				return strings.Join(lines, "\n"), nil
			}
		case <-timer.C:
			res := strings.Join(lines, "\n")
			if res == "" {
				return "", fmt.Errorf("timeout waiting for %s", cmd)
			}
			return res, nil
		}
	}
}

func (d *serialDevice) sendPDUSubmit(tpduLen int, pduHex string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return fmt.Errorf("port closed")
	}
	for len(d.respCh) > 0 {
		<-d.respCh
	}
	d.respMu.Lock()
	d.inCmd = true
	d.respMu.Unlock()
	defer func() {
		d.respMu.Lock()
		d.inCmd = false
		d.respMu.Unlock()
	}()

	cmd := fmt.Sprintf("AT+CMGS=%d\r", tpduLen)
	if _, err := d.port.Write([]byte(cmd)); err != nil {
		return err
	}
	time.Sleep(350 * time.Millisecond)
	if _, err := d.port.Write(append([]byte(pduHex), 0x1A)); err != nil {
		return err
	}

	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	for {
		select {
		case line := <-d.respCh:
			t := strings.TrimSpace(line)
			if t == "OK" {
				return nil
			}
			if t == "ERROR" || strings.HasPrefix(t, "+CMS ERROR") || strings.HasPrefix(t, "+CME ERROR") {
				return fmt.Errorf("modem rejected SMS: %s", t)
			}
		case <-timer.C:
			return fmt.Errorf("timeout waiting for SMS send confirmation")
		}
	}
}

// ---- Parsing helpers ----

func cleanATLines(resp string) []string {
	var out []string
	for _, l := range strings.Split(resp, "\n") {
		l = strings.TrimSpace(l)
		if l != "" && l != "OK" && l != "ERROR" {
			out = append(out, l)
		}
	}
	return out
}

func extractDigits(s string, minLen, maxLen int) string {
	re := regexp.MustCompile(fmt.Sprintf(`\d{%d,%d}`, minLen, maxLen))
	return re.FindString(s)
}

func parseCSQ(resp string) (int, int) {
	re := regexp.MustCompile(`\+CSQ:\s*(\d+)`)
	m := re.FindStringSubmatch(resp)
	if len(m) < 2 {
		return 99, 0
	}
	csq, _ := strconv.Atoi(m[1])
	if csq >= 99 || csq < 0 {
		return 99, 0
	}
	pct := int(float64(csq) / 31.0 * 100.0)
	if pct > 100 {
		pct = 100
	}
	return csq, pct
}

func parseCOPS(resp string) string {
	re := regexp.MustCompile(`"(\d{5,6})"`)
	m := re.FindStringSubmatch(resp)
	if len(m) >= 2 {
		return m[1]
	}
	return ""
}

func parseCMGLIndex(line string) int {
	re := regexp.MustCompile(`\+CMGL:\s*(\d+)`)
	m := re.FindStringSubmatch(line)
	if len(m) >= 2 {
		n, err := strconv.Atoi(m[1])
		if err == nil {
			return n
		}
	}
	return -1
}

func mockATResponse(sl model.Slot, cmd string) string {
	up := strings.ToUpper(strings.TrimSpace(cmd))
	switch {
	case up == "AT":
		return "OK"
	case up == "ATI":
		return fmt.Sprintf("M-SMS Virtual\r\n%s\r\n%s\r\nOK", sl.Model, sl.Firmware)
	case up == "AT+CSQ":
		return fmt.Sprintf("+CSQ: %d,99\r\nOK", sl.SignalCSQ)
	case up == "AT+CPIN?":
		return "+CPIN: READY\r\nOK"
	case up == "AT+CIMI":
		return fmt.Sprintf("%s\r\nOK", sl.IMSI)
	case up == "AT+MCCID" || up == "AT+ICCID":
		return fmt.Sprintf("+ICCID: %s\r\nOK", sl.ICCID)
	case up == "AT+CIREG?":
		if sl.IMSRegistered {
			return "+CIREG: 1,1,15\r\nOK"
		}
		return "+CIREG: 1,0,0\r\nOK"
	case up == "AT+CSIM=?":
		return "OK"
	case up == "AT#MSMS_INFO":
		return "+MSMS: " + sl.BridgeInfo + "\r\nOK"
	default:
		return fmt.Sprintf("+VIRTUAL: simulated response for %s\r\nOK", cmd)
	}
}
