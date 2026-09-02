// Package repo defines the persistence interfaces the handlers depend on.
// Implementations: internal/store/sqlite (production), internal/repo/memory
// (tests). Getters report a missing row as a zero value with a nil error.
package repo

import "chattie/internal/model"

type UserRepo interface {
	CreateUser(id, displayName string, createdAt int64) (*model.User, error)
	GetUser(id string) (*model.User, error) // (nil, nil) if absent
	UpdateDisplayName(id, name string) error
	GetDisplayNames(userIDs []string) (map[string]string, error)
}

type RoomRepo interface {
	EnsureLobby() error
	CreateRoom(id, roomType, name, createdBy string, createdAt int64) (*model.Room, error)
	GetRoom(id string) (*model.Room, error) // (nil, nil) if absent
	DeleteRoom(id string) error
	GetUserRooms(userID string) ([]model.Room, error)
}

type MemberRepo interface {
	AddMember(roomID, userID string, joinedAt int64) error
	IsMember(roomID, userID string) (bool, error)
	GetRoomMembers(roomID string) ([]string, error)
}

type MessageRepo interface {
	SaveMessage(roomID, senderID, content string, sentAt int64) (*model.Message, error)
	GetMessages(roomID string, limit int) ([]model.Message, error)
}

type Health interface{ Ping() error }

// Store is the full persistence surface used by the handlers. Depend on the
// narrower interfaces above where a component only needs one of them.
type Store interface {
	UserRepo
	RoomRepo
	MemberRepo
	MessageRepo
	Health
}
