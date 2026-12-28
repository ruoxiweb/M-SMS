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
	OnState       func(state string, errMsg string)
	OnLog         func(line string)
	OnSMS         func(fullPDUHex string)
	OnPhoneNumber func(phone string)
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

		var ikeSess *IKESession
		var ims *IMSClient
		var lastErr error

		sess, err := DialEPDG(ctx, IKEConfig{
			EPDGHost: epdgHost,
			ProxyURL: proxyURL,
			NAI:      nai,
			APN:      "ims",
			AKA:      aka,
			Logf:     func(f string, a ...any) { logf("[ePDG] "+f, a...) },
		})
		if err != nil {
			lastErr = err
		} else {
			r.mu.Lock()
			at.ike = sess
			r.mu.Unlock()

			setState("tunnel_up", "")
			if len(sess.PCSCFIPs) == 0 {
				_ = sess.Close()
				lastErr = fmt.Errorf("ePDG tunnel established, but no P-CSCF IP returned in CFG_REPLY")
			} else {
				var regErr error
				for _, pcscf := range sess.PCSCFIPs {
					cand := NewIMSClient(
						sess.Tunnel,
						pcscf,
						id,
						simClient.AuthenticateAKA,
						cb.OnSMS,
						func(f string, a ...any) { logf("[IMS] "+f, a...) },
					)
					cand.IKE = sess
					cand.OnPhoneNumber = cb.OnPhoneNumber
					if err := cand.Register(ctx); err != nil {
						logf("[VoWiFi] P-CSCF %s registration failed: %v", pcscf, err)
						regErr = err
						continue
					}
					ims = cand
					ikeSess = sess
					regErr = nil
					break
				}
				if ims == nil {
					_ = sess.Close()
					lastErr = regErr
				}
			}
		}
		if lastErr != nil || ims == nil || ikeSess == nil {
			logf("[VoWiFi] ERROR: %v", lastErr)
			setState("error", lastErr.Error())
			return
		}
		defer ikeSess.Close()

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
