package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/m-sms/m-sms/internal/model"
	_ "modernc.org/sqlite"
)

type Store struct {
	db *sql.DB
}

func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // SQLite single-writer safety
	if _, err := db.Exec(`PRAGMA journal_mode=WAL; PRAGMA busy_timeout=5000;`); err != nil {
		_ = db.Close()
		return nil, err
	}
	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error {
	return s.db.Close()
}

func (s *Store) migrate() error {
	schema := `
CREATE TABLE IF NOT EXISTS slots (
	id TEXT PRIMARY KEY,
	iccid TEXT NOT NULL DEFAULT '',
	imsi TEXT NOT NULL DEFAULT '',
	phone_number TEXT NOT NULL DEFAULT '',
	alias TEXT NOT NULL DEFAULT '',
	port TEXT NOT NULL DEFAULT '',
	model TEXT NOT NULL DEFAULT '',
	firmware TEXT NOT NULL DEFAULT '',
	bridge_info TEXT NOT NULL DEFAULT '',
	operator TEXT NOT NULL DEFAULT '',
	mcc_mnc TEXT NOT NULL DEFAULT '',
	signal_csq INTEGER NOT NULL DEFAULT 99,
	signal_percent INTEGER NOT NULL DEFAULT 0,
	network_type TEXT NOT NULL DEFAULT '',
	volte_enabled INTEGER NOT NULL DEFAULT 0,
	ims_registered INTEGER NOT NULL DEFAULT 0,
	mode TEXT NOT NULL DEFAULT '4g',
	status TEXT NOT NULL DEFAULT 'offline',
	virtual INTEGER NOT NULL DEFAULT 0,
	vowifi_json TEXT NOT NULL DEFAULT '{}',
	last_seen DATETIME NOT NULL,
	created_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS messages (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	slot_id TEXT NOT NULL,
	slot_alias TEXT NOT NULL DEFAULT '',
	direction TEXT NOT NULL DEFAULT 'in',
	peer TEXT NOT NULL,
	content TEXT NOT NULL,
	otp_code TEXT NOT NULL DEFAULT '',
	channel TEXT NOT NULL DEFAULT '4g',
	encoding TEXT NOT NULL DEFAULT 'UCS2',
	timestamp DATETIME NOT NULL,
	forward_status TEXT NOT NULL DEFAULT 'none',
	is_read INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_messages_slot_ts ON messages(slot_id, timestamp DESC);
CREATE INDEX IF NOT EXISTS idx_messages_ts ON messages(timestamp DESC);

CREATE TABLE IF NOT EXISTS forwarders (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	type TEXT NOT NULL,
	enabled INTEGER NOT NULL DEFAULT 1,
	slot_ids_json TEXT NOT NULL DEFAULT '[]',
	keyword_filter TEXT NOT NULL DEFAULT '',
	config_json TEXT NOT NULL DEFAULT '{}',
	created_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS forward_logs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	message_id INTEGER NOT NULL,
	forwarder_id TEXT NOT NULL,
	forwarder_name TEXT NOT NULL,
	status TEXT NOT NULL,
	error TEXT NOT NULL DEFAULT '',
	timestamp DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS app_settings (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL DEFAULT '{}'
);
`
	_, err := s.db.Exec(schema)
	if err != nil {
		return err
	}
	// Idempotent migration for existing databases
	_, _ = s.db.Exec(`ALTER TABLE slots ADD COLUMN note TEXT NOT NULL DEFAULT ''`)
	return nil
}

func (s *Store) UpsertSlot(slot model.Slot) error {
	if slot.CreatedAt.IsZero() {
		slot.CreatedAt = time.Now()
	}
	if slot.LastSeen.IsZero() {
		slot.LastSeen = time.Now()
	}
	if slot.Mode == "" {
		slot.Mode = "4g"
	}
	vwBytes, _ := json.Marshal(slot.VoWiFi)
	_, err := s.db.Exec(`
INSERT INTO slots (
	id, iccid, imsi, phone_number, alias, note, port, model, firmware, bridge_info,
	operator, mcc_mnc, signal_csq, signal_percent, network_type,
	volte_enabled, ims_registered, mode, status, virtual, vowifi_json, last_seen, created_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
	iccid = excluded.iccid,
	imsi = excluded.imsi,
	phone_number = CASE WHEN excluded.phone_number != '' THEN excluded.phone_number ELSE slots.phone_number END,
	alias = CASE WHEN excluded.alias != '' THEN excluded.alias ELSE slots.alias END,
	note = CASE WHEN excluded.note != '' THEN excluded.note ELSE slots.note END,
	port = excluded.port,
	model = excluded.model,
	firmware = excluded.firmware,
	bridge_info = excluded.bridge_info,
	operator = excluded.operator,
	mcc_mnc = excluded.mcc_mnc,
	signal_csq = excluded.signal_csq,
	signal_percent = excluded.signal_percent,
	network_type = excluded.network_type,
	volte_enabled = excluded.volte_enabled,
	ims_registered = excluded.ims_registered,
	mode = CASE WHEN excluded.mode != '' THEN excluded.mode ELSE slots.mode END,
	status = excluded.status,
	virtual = excluded.virtual,
	vowifi_json = excluded.vowifi_json,
	last_seen = excluded.last_seen
`,
		slot.ID, slot.ICCID, slot.IMSI, slot.PhoneNumber, slot.Alias, slot.Note, slot.Port,
		slot.Model, slot.Firmware, slot.BridgeInfo, slot.Operator, slot.MCCMNC,
		slot.SignalCSQ, slot.SignalPercent, slot.NetworkType,
		boolToInt(slot.VoLTEEnabled), boolToInt(slot.IMSRegistered),
		slot.Mode, slot.Status, boolToInt(slot.Virtual), string(vwBytes),
		slot.LastSeen, slot.CreatedAt,
	)
	return err
}

func (s *Store) GetSlot(id string) (*model.Slot, error) {
	row := s.db.QueryRow(`
SELECT id, iccid, imsi, phone_number, alias, note, port, model, firmware, bridge_info,
       operator, mcc_mnc, signal_csq, signal_percent, network_type,
       volte_enabled, ims_registered, mode, status, virtual, vowifi_json, last_seen, created_at
FROM slots WHERE id = ?`, id)
	slot, err := scanSlot(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return &slot, err
}

func (s *Store) ListSlots() ([]model.Slot, error) {
	rows, err := s.db.Query(`
SELECT s.id, s.iccid, s.imsi, s.phone_number, s.alias, s.note, s.port, s.model, s.firmware, s.bridge_info,
       s.operator, s.mcc_mnc, s.signal_csq, s.signal_percent, s.network_type,
       s.volte_enabled, s.ims_registered, s.mode, s.status, s.virtual, s.vowifi_json, s.last_seen, s.created_at,
       (SELECT COUNT(*) FROM messages m WHERE m.slot_id = s.id AND m.is_read = 0 AND m.direction = 'in') AS unread
FROM slots s
ORDER BY s.created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]model.Slot, 0)
	for rows.Next() {
		var sl model.Slot
		var volte, ims, virt int
		var vwJSON string
		if err := rows.Scan(
			&sl.ID, &sl.ICCID, &sl.IMSI, &sl.PhoneNumber, &sl.Alias, &sl.Note, &sl.Port,
			&sl.Model, &sl.Firmware, &sl.BridgeInfo, &sl.Operator, &sl.MCCMNC,
			&sl.SignalCSQ, &sl.SignalPercent, &sl.NetworkType,
			&volte, &ims, &sl.Mode, &sl.Status, &virt, &vwJSON, &sl.LastSeen, &sl.CreatedAt,
			&sl.UnreadCount,
		); err != nil {
			return nil, err
		}
		sl.VoLTEEnabled = volte != 0
		sl.IMSRegistered = ims != 0
		sl.Virtual = virt != 0
		_ = json.Unmarshal([]byte(vwJSON), &sl.VoWiFi)
		out = append(out, sl)
	}
	return out, nil
}

func (s *Store) DeleteSlot(id string) error {
	_, err := s.db.Exec(`DELETE FROM slots WHERE id = ?`, id)
	return err
}

func (s *Store) UpdateSlotConfig(id, alias, note, phone, mode string, vw model.VoWiFiConfig) error {
	vwBytes, _ := json.Marshal(vw)
	if _, err := s.db.Exec(`
UPDATE slots SET alias = ?, note = ?, phone_number = ?, mode = ?, vowifi_json = ? WHERE id = ?`,
		alias, note, phone, mode, string(vwBytes), id); err != nil {
		return err
	}
	if alias != "" {
		_, _ = s.db.Exec(`UPDATE messages SET slot_alias = ? WHERE slot_id = ?`, alias, id)
	}
	return nil
}

func (s *Store) InsertMessage(msg model.Message) (int64, error) {
	if msg.Timestamp.IsZero() {
		msg.Timestamp = time.Now()
	}
	res, err := s.db.Exec(`
INSERT INTO messages (slot_id, slot_alias, direction, peer, content, otp_code, channel, encoding, timestamp, forward_status, is_read)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		msg.SlotID, msg.SlotAlias, msg.Direction, msg.Peer, msg.Content,
		msg.OTPCode, msg.Channel, msg.Encoding, msg.Timestamp, msg.ForwardStatus, boolToInt(msg.IsRead),
	)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Store) UpdateMessageForwardStatus(id int64, status string) error {
	_, err := s.db.Exec(`UPDATE messages SET forward_status = ? WHERE id = ?`, status, id)
	return err
}

func (s *Store) CountMessagesSince(since time.Time) (int, error) {
	var cnt int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM messages WHERE direction = 'in' AND timestamp >= ?`, since).Scan(&cnt)
	return cnt, err
}

func (s *Store) GetReportConfig() (model.ReportConfig, error) {
	cfg := model.ReportConfig{
		DailyEnabled:        false,
		DailyTime:           "09:00",
		NotifyDeviceOnline:  true,
		NotifyDeviceOffline: true,
		NotifyVoWiFiAlert:   true,
	}
	var raw string
	err := s.db.QueryRow(`SELECT value FROM app_settings WHERE key = 'report_config'`).Scan(&raw)
	if err == sql.ErrNoRows {
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	_ = json.Unmarshal([]byte(raw), &cfg)
	if cfg.DailyTime == "" {
		cfg.DailyTime = "09:00"
	}
	return cfg, nil
}

func (s *Store) SaveReportConfig(cfg model.ReportConfig) error {
	if cfg.DailyTime == "" {
		cfg.DailyTime = "09:00"
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`
INSERT INTO app_settings (key, value) VALUES ('report_config', ?)
ON CONFLICT(key) DO UPDATE SET value = excluded.value`, string(raw))
	return err
}

func (s *Store) MarkSlotRead(slotID string) error {
	if slotID == "" || slotID == "all" {
		_, err := s.db.Exec(`UPDATE messages SET is_read = 1 WHERE is_read = 0`)
		return err
	}
	_, err := s.db.Exec(`UPDATE messages SET is_read = 1 WHERE slot_id = ? AND is_read = 0`, slotID)
	return err
}

func (s *Store) MarkMessageRead(id int64) error {
	_, err := s.db.Exec(`UPDATE messages SET is_read = 1 WHERE id = ?`, id)
	return err
}

func (s *Store) ListMessages(slotID, query string, limit int) ([]model.Message, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	sqlStr := `
SELECT id, slot_id, slot_alias, direction, peer, content, otp_code, channel, encoding, timestamp, forward_status, is_read
FROM messages WHERE 1=1`
	var args []any
	if slotID != "" && slotID != "all" {
		sqlStr += ` AND slot_id = ?`
		args = append(args, slotID)
	}
	if query != "" {
		sqlStr += ` AND (content LIKE ? OR peer LIKE ? OR otp_code LIKE ?)`
		like := "%" + query + "%"
		args = append(args, like, like, like)
	}
	sqlStr += ` ORDER BY timestamp DESC, id DESC LIMIT ?`
	args = append(args, limit)

	rows, err := s.db.Query(sqlStr, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]model.Message, 0)
	for rows.Next() {
		var m model.Message
		var isRead int
		if err := rows.Scan(
			&m.ID, &m.SlotID, &m.SlotAlias, &m.Direction, &m.Peer, &m.Content,
			&m.OTPCode, &m.Channel, &m.Encoding, &m.Timestamp, &m.ForwardStatus, &isRead,
		); err != nil {
			return nil, err
		}
		m.IsRead = isRead != 0
		out = append(out, m)
	}
	return out, nil
}

func (s *Store) SaveForwarder(f model.Forwarder) error {
	if f.CreatedAt.IsZero() {
		f.CreatedAt = time.Now()
	}
	slotBytes, _ := json.Marshal(f.SlotIDs)
	cfgBytes, _ := json.Marshal(f.Config)
	_, err := s.db.Exec(`
INSERT INTO forwarders (id, name, type, enabled, slot_ids_json, keyword_filter, config_json, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
	name = excluded.name,
	type = excluded.type,
	enabled = excluded.enabled,
	slot_ids_json = excluded.slot_ids_json,
	keyword_filter = excluded.keyword_filter,
	config_json = excluded.config_json
`,
		f.ID, f.Name, f.Type, boolToInt(f.Enabled), string(slotBytes), f.KeywordFilter, string(cfgBytes), f.CreatedAt,
	)
	return err
}

func (s *Store) DeleteForwarder(id string) error {
	_, err := s.db.Exec(`DELETE FROM forwarders WHERE id = ?`, id)
	return err
}

func (s *Store) ListForwarders() ([]model.Forwarder, error) {
	rows, err := s.db.Query(`
SELECT id, name, type, enabled, slot_ids_json, keyword_filter, config_json, created_at
FROM forwarders ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]model.Forwarder, 0)
	for rows.Next() {
		var f model.Forwarder
		var en int
		var slotJSON, cfgJSON string
		if err := rows.Scan(&f.ID, &f.Name, &f.Type, &en, &slotJSON, &f.KeywordFilter, &cfgJSON, &f.CreatedAt); err != nil {
			return nil, err
		}
		f.Enabled = en != 0
		_ = json.Unmarshal([]byte(slotJSON), &f.SlotIDs)
		if f.SlotIDs == nil {
			f.SlotIDs = []string{}
		}
		_ = json.Unmarshal([]byte(cfgJSON), &f.Config)
		if f.Config == nil {
			f.Config = map[string]string{}
		}
		out = append(out, f)
	}
	return out, nil
}

func (s *Store) InsertForwardLog(l model.ForwardLog) (int64, error) {
	if l.Timestamp.IsZero() {
		l.Timestamp = time.Now()
	}
	res, err := s.db.Exec(`
INSERT INTO forward_logs (message_id, forwarder_id, forwarder_name, status, error, timestamp)
VALUES (?, ?, ?, ?, ?, ?)`,
		l.MessageID, l.ForwarderID, l.ForwarderName, l.Status, l.Error, l.Timestamp,
	)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Store) ListForwardLogs(limit int) ([]model.ForwardLog, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.db.Query(`
SELECT id, message_id, forwarder_id, forwarder_name, status, error, timestamp
FROM forward_logs ORDER BY timestamp DESC, id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]model.ForwardLog, 0)
	for rows.Next() {
		var l model.ForwardLog
		if err := rows.Scan(&l.ID, &l.MessageID, &l.ForwarderID, &l.ForwarderName, &l.Status, &l.Error, &l.Timestamp); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, nil
}

func scanSlot(row *sql.Row) (model.Slot, error) {
	var sl model.Slot
	var volte, ims, virt int
	var vwJSON string
	err := row.Scan(
		&sl.ID, &sl.ICCID, &sl.IMSI, &sl.PhoneNumber, &sl.Alias, &sl.Note, &sl.Port,
		&sl.Model, &sl.Firmware, &sl.BridgeInfo, &sl.Operator, &sl.MCCMNC,
		&sl.SignalCSQ, &sl.SignalPercent, &sl.NetworkType,
		&volte, &ims, &sl.Mode, &sl.Status, &virt, &vwJSON, &sl.LastSeen, &sl.CreatedAt,
	)
	if err != nil {
		return sl, err
	}
	sl.VoLTEEnabled = volte != 0
	sl.IMSRegistered = ims != 0
	sl.Virtual = virt != 0
	_ = json.Unmarshal([]byte(vwJSON), &sl.VoWiFi)
	return sl, nil
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func FormatOperatorName(mccmnc string) string {
	switch mccmnc {
	case "46000", "46002", "46004", "46007", "46008":
		return "中国移动"
	case "46001", "46006", "46009":
		return "中国联通"
	case "46003", "46005", "46011":
		return "中国电信"
	case "46015":
		return "中国广电"
	case "310260", "310240":
		return "T-Mobile / Ultra US"
	case "310410":
		return "AT&T US"
	case "23430", "234030":
		return "EE UK"
	case "23415", "234015":
		return "Vodafone UK"
	case "23420", "234020":
		return "Three UK"
	case "45400", "454000":
		return "CSL / ClubSim HK"
	case "45403", "454003":
		return "3HK"
	case "45412", "454012":
		return "CMHK"
	default:
		if mccmnc == "" {
			return "Unknown"
		}
		return fmt.Sprintf("PLMN %s", mccmnc)
	}
}
