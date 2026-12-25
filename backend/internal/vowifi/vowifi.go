package vowifi

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"
)

// CarrierPreset defines known ePDG and IMS parameters for global VoWiFi carriers.
type CarrierPreset struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Country  string `json:"country"`
	MCC      string `json:"mcc"`
	MNC      string `json:"mnc"`
	EPDGHost string `json:"epdg_host"`
	Notes    string `json:"notes"`
}

// Presets contains verified 3GPP ePDG endpoints for popular overseas carriers.
var Presets = []CarrierPreset{
	{
		ID:       "us-tmobile",
		Name:     "T-Mobile / Ultra Mobile / Mint (US)",
		Country:  "US",
		MCC:      "310",
		MNC:      "260",
		EPDGHost: "epdg.epc.mnc260.mcc310.pub.3gppnetwork.org",
		Notes:    "Requires E911 address enabled on carrier account; UDP 500/4500 via US IP recommended.",
	},
	{
		ID:       "us-tmobile-240",
		Name:     "T-Mobile / Ultra Mobile (MNC 240)",
		Country:  "US",
		MCC:      "310",
		MNC:      "240",
		EPDGHost: "epdg.epc.mnc240.mcc310.pub.3gppnetwork.org",
		Notes:    "Newer T-Mobile/Ultra Mobile SIMs use MNC 240.",
	},
	{
		ID:       "us-att",
		Name:     "AT&T (US)",
		Country:  "US",
		MCC:      "310",
		MNC:      "410",
		EPDGHost: "epdg.epc.mnc410.mcc310.pub.3gppnetwork.org",
		Notes:    "Requires Wi-Fi Calling provisioned on line.",
	},
	{
		ID:       "uk-ee",
		Name:     "EE (UK)",
		Country:  "GB",
		MCC:      "234",
		MNC:      "030",
		EPDGHost: "epdg.epc.mnc030.mcc234.pub.3gppnetwork.org",
		Notes:    "Supports SMS over IMS via ePDG.",
	},
	{
		ID:       "uk-vodafone",
		Name:     "Vodafone (UK)",
		Country:  "GB",
		MCC:      "234",
		MNC:      "015",
		EPDGHost: "epdg.epc.mnc015.mcc234.pub.3gppnetwork.org",
		Notes:    "UK residential IP recommended for ePDG handshake.",
	},
	{
		ID:       "uk-three",
		Name:     "Three (UK)",
		Country:  "GB",
		MCC:      "234",
		MNC:      "020",
		EPDGHost: "epdg.epc.mnc020.mcc234.pub.3gppnetwork.org",
		Notes:    "Supports VoWiFi & SMS over Wi-Fi.",
	},
	{
		ID:       "hk-csl",
		Name:     "CSL / ClubSim (HK)",
		Country:  "HK",
		MCC:      "454",
		MNC:      "000",
		EPDGHost: "epdg.epc.mnc000.mcc454.pub.3gppnetwork.org",
		Notes:    "Popular HK保号卡; enable VoWiFi in carrier app.",
	},
	{
		ID:       "hk-3hk",
		Name:     "3HK / SoSIM (HK)",
		Country:  "HK",
		MCC:      "454",
		MNC:      "003",
		EPDGHost: "epdg.epc.mnc003.mcc454.pub.3gppnetwork.org",
		Notes:    "3HK DIY eSIM / SoSIM.",
	},
	{
		ID:       "hk-cmhk",
		Name:     "CMHK (HK)",
		Country:  "HK",
		MCC:      "454",
		MNC:      "012",
		EPDGHost: "epdg.epc.mnc012.mcc454.pub.3gppnetwork.org",
		Notes:    "China Mobile Hong Kong.",
	},
}

// SIMAuthProvider abstracts AT+CSIM / AT+CGLA or PC/SC APDU execution for EAP-AKA authentication.
type SIMAuthProvider interface {
	GetIMSI(ctx context.Context) (string, error)
	TransmitAPDU(ctx context.Context, apduHex string) (string, error)
}

// DeriveEPDGHost computes the standard 3GPP TS 23.003 ePDG FQDN from MCC and MNC.
func DeriveEPDGHost(mcc, mnc string) string {
	mcc = strings.TrimSpace(mcc)
	mnc = strings.TrimSpace(mnc)
	if len(mcc) != 3 || (len(mnc) != 2 && len(mnc) != 3) {
		return ""
	}
	if len(mnc) == 2 {
		mnc = "0" + mnc
	}
	return fmt.Sprintf("epdg.epc.mnc%s.mcc%s.pub.3gppnetwork.org", mnc, mcc)
}

// ProbeResult reports ePDG DNS resolution and proxy configuration health.
type ProbeResult struct {
	EPDGHost    string   `json:"epdg_host"`
	ResolvedIPs []string `json:"resolved_ips"`
	ProxyValid  bool     `json:"proxy_valid"`
	ProxyNote   string   `json:"proxy_note"`
	Ready       bool     `json:"ready"`
	Error       string   `json:"error,omitempty"`
}

// ProbeConnectivity verifies ePDG DNS resolution and validates the optional per-SIM SOCKS5 UDP proxy URL.
func ProbeConnectivity(ctx context.Context, epdgHost, proxyURL string) ProbeResult {
	res := ProbeResult{EPDGHost: strings.TrimSpace(epdgHost)}
	if res.EPDGHost == "" {
		res.Error = "ePDG host is empty"
		return res
	}

	// Validate proxy URL if specified
	if strings.TrimSpace(proxyURL) == "" {
		res.ProxyValid = true
		res.ProxyNote = "Direct connection (ensure UDP 500/4500 is reachable)"
	} else {
		u, err := url.Parse(strings.TrimSpace(proxyURL))
		if err != nil || (u.Scheme != "socks5" && u.Scheme != "socks5h") || u.Host == "" {
			res.ProxyValid = false
			res.ProxyNote = "Must be socks5://host:port (UDP ASSOCIATE required for IKEv2/IPsec)"
			res.Error = res.ProxyNote
			return res
		}
		// Quick TCP check to SOCKS5 proxy port
		d := net.Dialer{Timeout: 3 * time.Second}
		conn, err := d.DialContext(ctx, "tcp", u.Host)
		if err != nil {
			res.ProxyValid = false
			res.ProxyNote = fmt.Sprintf("Cannot reach SOCKS5 proxy %s: %v", u.Host, err)
			res.Error = res.ProxyNote
			return res
		}
		_ = conn.Close()
		res.ProxyValid = true
		res.ProxyNote = fmt.Sprintf("SOCKS5 proxy %s reachable", u.Host)
	}

	resolver := &net.Resolver{}
	lookupCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	ips, err := resolver.LookupHost(lookupCtx, res.EPDGHost)
	if err != nil {
		res.Error = fmt.Sprintf("DNS lookup failed for %s: %v", res.EPDGHost, err)
		return res
	}
	res.ResolvedIPs = ips
	res.Ready = res.ProxyValid && len(ips) > 0
	return res
}
