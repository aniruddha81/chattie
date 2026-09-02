package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"chattie/internal/model"
	"chattie/internal/repo"
)

// queryTimeout bounds every DB call. The pool is a single connection, so
// one wedged query would otherwise stall the whole server.
const queryTimeout = 8 * time.Second

// Store is the SQLite-backed repo.Store.
type Store struct{ conn *sql.DB }

func New(conn *sql.DB) *Store { return &Store{conn: conn} }

var _ repo.Store = (*Store)(nil)

func (d *Store) ctx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), queryTimeout)
}

func (d *Store) Ping() error       { return d.conn.Ping() }
func (d *Store) Checkpoint() error { return Checkpoint(d.conn) }

// Optimize refreshes the query planner's stats; cheap enough to run on a timer.
func (d *Store) Optimize() error {
	ctx, cancel := d.ctx()
	defer cancel()
	_, err := d.conn.ExecContext(ctx, `PRAGMA optimize`)
	return err
}

// --- users ---

func (d *Store) CreateUser(id, displayName string, createdAt int64) (*model.User, error) {
	ctx, cancel := d.ctx()
	defer cancel()
	_, err := d.conn.ExecContext(ctx,
		`INSERT INTO users (id, display_name, created_at) VALUES (?, ?, ?)`,
		id, displayName, createdAt)
	if err != nil {
		return nil, err
	}
	return &model.User{ID: id, DisplayName: displayName, CreatedAt: createdAt}, nil
}

// GetUser returns (nil, nil) when no user has the given id.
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

func (d *Store) GetDisplayNames(userIDs []string) (map[string]string, error) {
	names := make(map[string]string, len(userIDs))
	if len(userIDs) == 0 {
		return names, nil
	}
	ph := make([]string, len(userIDs))
	args := make([]any, len(userIDs))
	for i, id := range userIDs {
		ph[i], args[i] = "?", id
	}
	ctx, cancel := d.ctx()
	defer cancel()
	rows, err := d.conn.QueryContext(ctx,
		fmt.Sprintf(`SELECT id, display_name FROM users WHERE id IN (%s)`, strings.Join(ph, ",")),
		args...)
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

// --- rooms ---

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
		time.Now().Unix())
	return err
}

func (d *Store) CreateRoom(id, roomType, name, createdBy string, createdAt int64) (*model.Room, error) {
	ctx, cancel := d.ctx()
	defer cancel()
	_, err := d.conn.ExecContext(ctx,
		`INSERT INTO rooms (id, type, name, created_by, created_at) VALUES (?, ?, ?, ?, ?)`,
		id, roomType, name, nullIfEmpty(createdBy), createdAt)
	if err != nil {
		return nil, err
	}
	return &model.Room{ID: id, Type: roomType, Name: name, CreatedBy: createdBy, CreatedAt: createdAt}, nil
}

// GetRoom returns (nil, nil) when no room has the given id.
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
	r.Name, r.CreatedBy = name.String, createdBy.String
	return &r, nil
}

func (d *Store) GetUserRooms(userID string) ([]model.Room, error) {
	ctx, cancel := d.ctx()
	defer cancel()
	rows, err := d.conn.QueryContext(ctx, `
		SELECT r.id, r.type, r.name, r.created_by, r.created_at
		FROM rooms r
		INNER JOIN room_members rm ON r.id = rm.room_id
		WHERE rm.user_id = ?
		ORDER BY r.type, r.created_at DESC`, userID)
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
		r.Name, r.CreatedBy = name.String, createdBy.String
		rooms = append(rooms, r)
	}
	return rooms, rows.Err()
}

func (d *Store) DeleteRoom(roomID string) error {
	ctx, cancel := d.ctx()
	defer cancel()
	tx, err := d.conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	for _, q := range []string{
		`DELETE FROM messages WHERE room_id = ?`,
		`DELETE FROM room_members WHERE room_id = ?`,
		`DELETE FROM rooms WHERE id = ? AND type = 'group'`,
	} {
		if _, err := tx.ExecContext(ctx, q, roomID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// --- members ---

func (d *Store) AddMember(roomID, userID string, joinedAt int64) error {
	ctx, cancel := d.ctx()
	defer cancel()
	_, err := d.conn.ExecContext(ctx,
		`INSERT OR IGNORE INTO room_members (room_id, user_id, joined_at) VALUES (?, ?, ?)`,
		roomID, userID, joinedAt)
	return err
}

// IsMember is an indexed point lookup (runs on every inbound message).
func (d *Store) IsMember(roomID, userID string) (bool, error) {
	ctx, cancel := d.ctx()
	defer cancel()
	var exists int
	err := d.conn.QueryRowContext(ctx,
		`SELECT 1 FROM room_members WHERE room_id = ? AND user_id = ? LIMIT 1`,
		roomID, userID).Scan(&exists)
	if err == sql.ErrNoRows {
		return false, nil
	}
	return err == nil, err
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

// --- messages ---

func (d *Store) SaveMessage(roomID, senderID, content string, sentAt int64) (*model.Message, error) {
	ctx, cancel := d.ctx()
	defer cancel()
	res, err := d.conn.ExecContext(ctx,
		`INSERT INTO messages (room_id, sender_id, content, sent_at) VALUES (?, ?, ?, ?)`,
		roomID, senderID, content, sentAt)
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	return &model.Message{ID: id, RoomID: roomID, SenderID: senderID, Content: content, SentAt: sentAt}, nil
}

// GetMessages returns up to limit messages in chronological order.
func (d *Store) GetMessages(roomID string, limit int) ([]model.Message, error) {
	if limit <= 0 {
		limit = 50
	}
	ctx, cancel := d.ctx()
	defer cancel()
	rows, err := d.conn.QueryContext(ctx, `
		SELECT id, room_id, sender_id, content, sent_at
		FROM messages WHERE room_id = ?
		ORDER BY sent_at DESC LIMIT ?`, roomID, limit)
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
	for i, j := 0, len(msgs)-1; i < j; i, j = i+1, j-1 {
		msgs[i], msgs[j] = msgs[j], msgs[i]
	}
	return msgs, nil
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}
