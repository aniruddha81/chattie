package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"math/big"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"chattie/internal/model"
)

const (
	idChars       = "0123456789ABCDEFGHJKLMNPQRSTUVWXYZ"
	MaxContentLen = 2000
	MaxNameLen    = 40

	// queryTimeout bounds every DB call. The connection pool is a single
	// connection (see db.go), so one stuck query would otherwise stall the
	// entire server; this guarantees callers get an error back instead of
	// hanging forever on a wedged disk/lock.
	queryTimeout = 8 * time.Second
)

// ctx returns a bounded context for a single DB call.
func (d *Store) ctx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), queryTimeout)
}

func generateID(n int) string {
	b := make([]byte, n)
	max := big.NewInt(int64(len(idChars)))
	for i := range b {
		v, err := rand.Int(rand.Reader, max)
		if err != nil {
			// fallback unlikely path
			b[i] = idChars[time.Now().UnixNano()%int64(len(idChars))]
			continue
		}
		b[i] = idChars[v.Int64()]
	}
	return string(b)
}

func SanitizeContent(content string) (string, bool) {
	content = strings.TrimSpace(content)
	if content == "" {
		return "", false
	}
	if utf8.RuneCountInString(content) > MaxContentLen {
		runes := []rune(content)
		content = string(runes[:MaxContentLen])
	}
	return content, true
}

// SanitizeName trims and bounds a display name or room name so a single
// pathological input can't bloat storage or in-memory hub state.
func SanitizeName(name string) (string, bool) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", false
	}
	if utf8.RuneCountInString(name) > MaxNameLen {
		runes := []rune(name)
		name = string(runes[:MaxNameLen])
	}
	return name, true
}

func GenerateUserID() string {
	return generateID(6)
}

func GenerateRoomID() string {
	return generateID(6)
}

func DMRoomID(userA, userB string) string {
	ids := []string{userA, userB}
	sort.Strings(ids)
	h := sha256.Sum256([]byte(ids[0] + ":" + ids[1]))
	return "dm_" + hex.EncodeToString(h[:8])
}

func (d *Store) CreateUser(id, displayName string, createdAt int64) (*model.User, error) {
	ctx, cancel := d.ctx()
	defer cancel()
	_, err := d.conn.ExecContext(ctx,
		`INSERT INTO users (id, display_name, created_at) VALUES (?, ?, ?)`,
		id, displayName, createdAt,
	)
	if err != nil {
		return nil, err
	}
	return &model.User{ID: id, DisplayName: displayName, CreatedAt: createdAt}, nil
}

func (d *Store) GetUser(id string) (*model.User, error) {
	ctx, cancel := d.ctx()
	defer cancel()
	var u model.User
	err := d.conn.QueryRowContext(ctx,
		`SELECT id, display_name, created_at FROM users WHERE id = ?`, id,
	).Scan(&u.ID, &u.DisplayName, &u.CreatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
}

func (d *Store) UpdateDisplayName(id, name string) error {
	ctx, cancel := d.ctx()
	defer cancel()
	_, err := d.conn.ExecContext(ctx, `UPDATE users SET display_name = ? WHERE id = ?`, name, id)
	return err
}

func (d *Store) EnsureLobby() error {
	ctx, cancel := d.ctx()
	defer cancel()
	var exists int
	err := d.conn.QueryRowContext(ctx, `SELECT 1 FROM rooms WHERE id = 'lobby' LIMIT 1`).Scan(&exists)
	if err == nil {
		return nil
	}
	if err != sql.ErrNoRows {
		return err
	}
	_, err = d.conn.ExecContext(ctx,
		`INSERT INTO rooms (id, type, name, created_by, created_at) VALUES ('lobby', 'lobby', 'Lobby', NULL, ?)`,
		time.Now().Unix(),
	)
	return err
}

func (d *Store) CreateRoom(id, roomType, name, createdBy string, createdAt int64) (*model.Room, error) {
	ctx, cancel := d.ctx()
	defer cancel()
	_, err := d.conn.ExecContext(ctx,
		`INSERT INTO rooms (id, type, name, created_by, created_at) VALUES (?, ?, ?, ?, ?)`,
		id, roomType, name, nullIfEmpty(createdBy), createdAt,
	)
	if err != nil {
		return nil, err
	}
	return &model.Room{
		ID:        id,
		Type:      roomType,
		Name:      name,
		CreatedBy: createdBy,
		CreatedAt: createdAt,
	}, nil
}

func (d *Store) GetRoom(id string) (*model.Room, error) {
	ctx, cancel := d.ctx()
	defer cancel()
	var r model.Room
	var name, createdBy sql.NullString
	err := d.conn.QueryRowContext(ctx,
		`SELECT id, type, name, created_by, created_at FROM rooms WHERE id = ?`, id,
	).Scan(&r.ID, &r.Type, &name, &createdBy, &r.CreatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if name.Valid {
		r.Name = name.String
	}
	if createdBy.Valid {
		r.CreatedBy = createdBy.String
	}
	return &r, nil
}

func (d *Store) AddMember(roomID, userID string, joinedAt int64) error {
	ctx, cancel := d.ctx()
	defer cancel()
	_, err := d.conn.ExecContext(ctx,
		`INSERT OR IGNORE INTO room_members (room_id, user_id, joined_at) VALUES (?, ?, ?)`,
		roomID, userID, joinedAt,
	)
	return err
}

// IsMember uses an indexed point lookup (PK is room_id, user_id) capped at a
// single row instead of COUNT(*), so it doesn't scan past the first match —
// this runs on every inbound chat message, so it matters.
func (d *Store) IsMember(roomID, userID string) (bool, error) {
	ctx, cancel := d.ctx()
	defer cancel()
	var exists int
	err := d.conn.QueryRowContext(ctx,
		`SELECT 1 FROM room_members WHERE room_id = ? AND user_id = ? LIMIT 1`,
		roomID, userID,
	).Scan(&exists)
	if err == sql.ErrNoRows {
		return false, nil
	}
	return err == nil, err
}

func (d *Store) GetUserRooms(userID string) ([]model.Room, error) {
	ctx, cancel := d.ctx()
	defer cancel()
	rows, err := d.conn.QueryContext(ctx, `
		SELECT r.id, r.type, r.name, r.created_by, r.created_at
		FROM rooms r
		INNER JOIN room_members rm ON r.id = rm.room_id
		WHERE rm.user_id = ?
		ORDER BY r.type, r.created_at DESC
	`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var rooms []model.Room
	for rows.Next() {
		var r model.Room
		var name, createdBy sql.NullString
		if err := rows.Scan(&r.ID, &r.Type, &name, &createdBy, &r.CreatedAt); err != nil {
			return nil, err
		}
		if name.Valid {
			r.Name = name.String
		}
		if createdBy.Valid {
			r.CreatedBy = createdBy.String
		}
		rooms = append(rooms, r)
	}
	return rooms, rows.Err()
}

func (d *Store) SaveMessage(roomID, senderID, content string, sentAt int64) (*model.Message, error) {
	ctx, cancel := d.ctx()
	defer cancel()
	res, err := d.conn.ExecContext(ctx,
		`INSERT INTO messages (room_id, sender_id, content, sent_at) VALUES (?, ?, ?, ?)`,
		roomID, senderID, content, sentAt,
	)
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	return &model.Message{
		ID:       id,
		RoomID:   roomID,
		SenderID: senderID,
		Content:  content,
		SentAt:   sentAt,
	}, nil
}

func (d *Store) GetMessages(roomID string, limit int) ([]model.Message, error) {
	if limit <= 0 {
		limit = 50
	}
	ctx, cancel := d.ctx()
	defer cancel()
	rows, err := d.conn.QueryContext(ctx, `
		SELECT id, room_id, sender_id, content, sent_at
		FROM messages
		WHERE room_id = ?
		ORDER BY sent_at DESC
		LIMIT ?
	`, roomID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	msgs := make([]model.Message, 0, limit)
	for rows.Next() {
		var m model.Message
		if err := rows.Scan(&m.ID, &m.RoomID, &m.SenderID, &m.Content, &m.SentAt); err != nil {
			return nil, err
		}
		msgs = append(msgs, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// reverse to chronological order
	for i, j := 0, len(msgs)-1; i < j; i, j = i+1, j-1 {
		msgs[i], msgs[j] = msgs[j], msgs[i]
	}
	return msgs, nil
}

func (d *Store) GetRoomMembers(roomID string) ([]string, error) {
	ctx, cancel := d.ctx()
	defer cancel()
	rows, err := d.conn.QueryContext(ctx, `SELECT user_id FROM room_members WHERE room_id = ?`, roomID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var members []string
	for rows.Next() {
		var uid string
		if err := rows.Scan(&uid); err != nil {
			return nil, err
		}
		members = append(members, uid)
	}
	return members, rows.Err()
}

func (d *Store) DeleteRoom(roomID string) error {
	ctx, cancel := d.ctx()
	defer cancel()
	tx, err := d.conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `DELETE FROM messages WHERE room_id = ?`, roomID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM room_members WHERE room_id = ?`, roomID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM rooms WHERE id = ? AND type = 'group'`, roomID); err != nil {
		return err
	}

	return tx.Commit()
}

func (d *Store) Checkpoint() error {
	return Checkpoint(d.conn)
}

// Optimize refreshes SQLite's query-planner statistics for long-lived
// connections, per the sqlite docs' recommendation for apps that never
// reopen their connection. Cheap: it only touches tables whose stats look
// stale, so it's safe to run on a timer.
func (d *Store) Optimize() error {
	ctx, cancel := d.ctx()
	defer cancel()
	_, err := d.conn.ExecContext(ctx, `PRAGMA optimize`)
	return err
}

func (d *Store) Ping() error {
	return d.conn.Ping()
}

func (d *Store) GetDisplayNames(userIDs []string) (map[string]string, error) {
	names := make(map[string]string, len(userIDs))
	if len(userIDs) == 0 {
		return names, nil
	}
	placeholders := make([]string, len(userIDs))
	args := make([]any, len(userIDs))
	for i, id := range userIDs {
		placeholders[i] = "?"
		args[i] = id
	}
	query := fmt.Sprintf(
		`SELECT id, display_name FROM users WHERE id IN (%s)`,
		strings.Join(placeholders, ","),
	)
	ctx, cancel := d.ctx()
	defer cancel()
	rows, err := d.conn.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		names[id] = name
	}
	return names, rows.Err()
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

type Store struct {
	conn *sql.DB
}

func NewStore(conn *sql.DB) *Store {
	return &Store{conn: conn}
}
