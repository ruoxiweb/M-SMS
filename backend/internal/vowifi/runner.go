package vowifi

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/m-sms/m-sms/internal/simauth"
)

// SessionCallbacks receives live state changes, logs, and incoming SMS PDUs from a running VoWiFi tunnel.
type SessionCallbacks struct {
	OnState func(state string, errMsg string)
	OnLog   func(line string)
	OnSMS   func(fullPDUHex string)
}

type activeTunnel struct {
	cancel context.CancelFunc
	ike    *IKESession
	state  string
}

// Runner coordinates concurrent per-SIM Software VoWiFi tunnels (1 independent goroutine + UDP/SOCKS5 socket per SIM).
type Runner struct {
	mu      sync.Mutex
	tunnels map[string]*activeTunnel
}

func NewRunner() *Runner {
	return &Runner{tunnels: make(map[string]*activeTunnel)}
}

// Start launches a Route A VoWiFi session (SIM APDU -> ePDG IKEv2/EAP-AKA -> ESP -> IMS SIP) in the background.
func (r *Runner) Start(
	parentCtx context.Context,
	slotID string,
	simClient *simauth.Client,
	epdgOverride string,
	proxyURL string,
	cb SessionCallbacks,
) error {
	r.Stop(slotID)

	ctx, cancel := context.WithCancel(parentCtx)
	at := &activeTunnel{cancel: cancel, state: "authenticating"}

	r.mu.Lock()
	r.tunnels[slotID] = at
	r.mu.Unlock()

	logf := func(format string, args ...any) {
		if cb.OnLog != nil {
			cb.OnLog(fmt.Sprintf(format, args...))
		}
	}
	setState := func(st, errMsg string) {
		r.mu.Lock()
		if cur, ok := r.tunnels[slotID]; ok && cur == at {
			cur.state = st
		}
		r.mu.Unlock()
		if cb.OnState != nil {
			cb.OnState(st, errMsg)
		}
	}

	go func() {
		defer func() {
			r.mu.Lock()
			if cur, ok := r.tunnels[slotID]; ok && cur == at {
				delete(r.tunnels, slotID)
			}
			r.mu.Unlock()
		}()

		setState("authenticating", "")
		logf("[VoWiFi] Reading USIM/ISIM identity from card...")
		id, err := simClient.ReadIdentity(ctx)
		if err != nil || id.IMSI == "" {
			msg := fmt.Sprintf("Failed to read SIM identity via APDU: %v", err)
			logf("[VoWiFi] ERROR: %s", msg)
			setState("error", msg)
			return
		}

		epdgHost := strings.TrimSpace(epdgOverride)
		if epdgHost == "" {
			epdgHost = id.EPDGHost
		}
		nai := FormatNAI(id.IMSI, id.MCC, id.MNC, false)
		logf("[VoWiFi] SIM ready: MCC=%s MNC=%s ePDG=%s NAI=%s", id.MCC, id.MNC, epdgHost, nai)

		aka := &AKAEngine{
			Identity: nai,
			USIMAID:  id.USIMAID,
			AuthFunc: simClient.AuthenticateAKA,
		}

		ikeSess, err := DialEPDG(ctx, IKEConfig{
			EPDGHost: epdgHost,
			ProxyURL: proxyURL,
			NAI:      nai,
			APN:      "ims",
			AKA:      aka,
			Logf:     func(f string, a ...any) { logf("[ePDG] "+f, a...) },
		})
		if err != nil {
			logf("[VoWiFi] ERROR: %v", err)
			setState("error", err.Error())
			return
		}

		r.mu.Lock()
		at.ike = ikeSess
		r.mu.Unlock()
		defer ikeSess.Close()

		setState("tunnel_up", "")
		if len(ikeSess.PCSCFIPs) == 0 {
			msg := "ePDG tunnel established, but no P-CSCF IPv4 returned in CFG_REPLY"
			logf("[VoWiFi] WARNING: %s", msg)
			setState("error", msg)
			return
		}

		ims := NewIMSClient(
			ikeSess.Tunnel,
			ikeSess.PCSCFIPs[0],
			id,
			simClient.AuthenticateAKA,
			cb.OnSMS,
			func(f string, a ...any) { logf("[IMS] "+f, a...) },
		)
		if err := ims.Register(ctx); err != nil {
			logf("[VoWiFi] IMS registration error: %v", err)
			setState("error", err.Error())
			return
		}

		setState("registered", "")
		if err := ims.ServeLoop(ctx); err != nil && ctx.Err() == nil {
			logf("[VoWiFi] Session ended: %v", err)
			setState("error", err.Error())
		} else {
			logf("[VoWiFi] Disconnected cleanly.")
			setState("idle", "")
		}
	}()

	return nil
}

// Stop terminates an active VoWiFi tunnel for the given slot.
func (r *Runner) Stop(slotID string) {
	r.mu.Lock()
	at, ok := r.tunnels[slotID]
	if ok {
		delete(r.tunnels, slotID)
	}
	r.mu.Unlock()
	if ok {
		at.cancel()
		if at.ike != nil {
			_ = at.ike.Close()
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (r *Runner) StopAll() {
	r.mu.Lock()
	ids := make([]string, 0, len(r.tunnels))
	for id := range r.tunnels {
		ids = append(ids, id)
	}
	r.mu.Unlock()
	for _, id := range ids {
		r.Stop(id)
	}
}
