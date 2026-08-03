package db

import (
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

	"chattie/model"
)

const (
	idChars       = "0123456789ABCDEFGHJKLMNPQRSTUVWXYZ"
	MaxContentLen = 2000
)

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
	_, err := d.conn.Exec(
		`INSERT INTO users (id, display_name, created_at) VALUES (?, ?, ?)`,
		id, displayName, createdAt,
	)
	if err != nil {
		return nil, err
	}
	return &model.User{ID: id, DisplayName: displayName, CreatedAt: createdAt}, nil
}

func (d *Store) GetUser(id string) (*model.User, error) {
	var u model.User
	err := d.conn.QueryRow(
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
	_, err := d.conn.Exec(`UPDATE users SET display_name = ? WHERE id = ?`, name, id)
	return err
}

func (d *Store) EnsureLobby() error {
	var count int
	if err := d.conn.QueryRow(`SELECT COUNT(*) FROM rooms WHERE id = 'lobby'`).Scan(&count); err != nil {
		return err
	}
	if count > 0 {
		return nil
	}
	_, err := d.conn.Exec(
		`INSERT INTO rooms (id, type, name, created_by, created_at) VALUES ('lobby', 'lobby', 'Lobby', NULL, ?)`,
		time.Now().Unix(),
	)
	return err
}

func (d *Store) CreateRoom(id, roomType, name, createdBy string, createdAt int64) (*model.Room, error) {
	_, err := d.conn.Exec(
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
	var r model.Room
	var name, createdBy sql.NullString
	err := d.conn.QueryRow(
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
	_, err := d.conn.Exec(
		`INSERT OR IGNORE INTO room_members (room_id, user_id, joined_at) VALUES (?, ?, ?)`,
		roomID, userID, joinedAt,
	)
	return err
}

func (d *Store) IsMember(roomID, userID string) (bool, error) {
	var count int
	err := d.conn.QueryRow(
		`SELECT COUNT(*) FROM room_members WHERE room_id = ? AND user_id = ?`,
		roomID, userID,
	).Scan(&count)
	return count > 0, err
}

func (d *Store) GetUserRooms(userID string) ([]model.Room, error) {
	rows, err := d.conn.Query(`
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
	res, err := d.conn.Exec(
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
	rows, err := d.conn.Query(`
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

	var msgs []model.Message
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
	rows, err := d.conn.Query(`SELECT user_id FROM room_members WHERE room_id = ?`, roomID)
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
	tx, err := d.conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.Exec(`DELETE FROM messages WHERE room_id = ?`, roomID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM room_members WHERE room_id = ?`, roomID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM rooms WHERE id = ? AND type = 'group'`, roomID); err != nil {
		return err
	}

	return tx.Commit()
}

func (d *Store) Checkpoint() error {
	return Checkpoint(d.conn)
}

func (d *Store) Ping() error {
	return d.conn.Ping()
}

func (d *Store) GetDisplayNames(userIDs []string) (map[string]string, error) {
	names := make(map[string]string)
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
	rows, err := d.conn.Query(query, args...)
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
