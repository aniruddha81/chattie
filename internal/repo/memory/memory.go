// Package memory is an in-memory repo.Store for tests: same observable
// behaviour as the SQLite store (missing rows -> zero values, GetMessages
// chronological and limited) without touching disk.
package memory

import (
	"sort"
	"sync"

	"chattie/internal/model"
	"chattie/internal/repo"
)

type Store struct {
	mu       sync.Mutex
	users    map[string]model.User
	rooms    map[string]model.Room
	members  map[string]map[string]int64 // roomID -> userID -> joinedAt
	messages []model.Message
	nextID   int64

	PingErr error // when set, Ping returns it (simulate an unavailable DB)
}

func New() *Store {
	return &Store{
		users:   map[string]model.User{},
		rooms:   map[string]model.Room{},
		members: map[string]map[string]int64{},
	}
}

var _ repo.Store = (*Store)(nil)

func (s *Store) Ping() error { return s.PingErr }

func (s *Store) CreateUser(id, name string, createdAt int64) (*model.User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u := model.User{ID: id, DisplayName: name, CreatedAt: createdAt}
	s.users[id] = u
	return &u, nil
}

func (s *Store) GetUser(id string) (*model.User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if u, ok := s.users[id]; ok {
		return &u, nil
	}
	return nil, nil
}

func (s *Store) UpdateDisplayName(id, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if u, ok := s.users[id]; ok {
		u.DisplayName = name
		s.users[id] = u
	}
	return nil
}

func (s *Store) GetDisplayNames(ids []string) (map[string]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]string, len(ids))
	for _, id := range ids {
		if u, ok := s.users[id]; ok {
			out[id] = u.DisplayName
		}
	}
	return out, nil
}

func (s *Store) EnsureLobby() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.rooms["lobby"]; !ok {
		s.rooms["lobby"] = model.Room{ID: "lobby", Type: "lobby", Name: "Lobby"}
	}
	return nil
}

func (s *Store) CreateRoom(id, typ, name, createdBy string, createdAt int64) (*model.Room, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := model.Room{ID: id, Type: typ, Name: name, CreatedBy: createdBy, CreatedAt: createdAt}
	s.rooms[id] = r
	return &r, nil
}

func (s *Store) GetRoom(id string) (*model.Room, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r, ok := s.rooms[id]; ok {
		return &r, nil
	}
	return nil, nil
}

func (s *Store) DeleteRoom(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r, ok := s.rooms[id]; !ok || r.Type != "group" {
		return nil
	}
	delete(s.rooms, id)
	delete(s.members, id)
	kept := s.messages[:0]
	for _, m := range s.messages {
		if m.RoomID != id {
			kept = append(kept, m)
		}
	}
	s.messages = kept
	return nil
}

func (s *Store) GetUserRooms(userID string) ([]model.Room, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var rooms []model.Room
	for id, m := range s.members {
		if _, ok := m[userID]; ok {
			if r, ok := s.rooms[id]; ok {
				rooms = append(rooms, r)
			}
		}
	}
	sort.SliceStable(rooms, func(i, j int) bool {
		if rooms[i].Type != rooms[j].Type {
			return rooms[i].Type < rooms[j].Type
		}
		return rooms[i].CreatedAt > rooms[j].CreatedAt
	})
	return rooms, nil
}

func (s *Store) AddMember(roomID, userID string, joinedAt int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.members[roomID] == nil {
		s.members[roomID] = map[string]int64{}
	}
	if _, ok := s.members[roomID][userID]; !ok {
		s.members[roomID][userID] = joinedAt
	}
	return nil
}

func (s *Store) IsMember(roomID, userID string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.members[roomID][userID]
	return ok, nil
}

func (s *Store) GetRoomMembers(roomID string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for uid := range s.members[roomID] {
		out = append(out, uid)
	}
	return out, nil
}

func (s *Store) SaveMessage(roomID, senderID, content string, sentAt int64) (*model.Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextID++
	m := model.Message{ID: s.nextID, RoomID: roomID, SenderID: senderID, Content: content, SentAt: sentAt}
	s.messages = append(s.messages, m)
	return &m, nil
}

func (s *Store) GetMessages(roomID string, limit int) ([]model.Message, error) {
	if limit <= 0 {
		limit = 50
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var all []model.Message
	for _, m := range s.messages {
		if m.RoomID == roomID {
			all = append(all, m)
		}
	}
	if len(all) > limit {
		all = all[len(all)-limit:]
	}
	return all, nil
}
