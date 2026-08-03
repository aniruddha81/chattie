package model

type User struct {
	ID          string `json:"user_id"`
	DisplayName string `json:"display_name"`
	CreatedAt   int64  `json:"created_at"`
}

type Room struct {
	ID        string `json:"room_id"`
	Type      string `json:"type"`
	Name      string `json:"name,omitempty"`
	CreatedBy string `json:"created_by,omitempty"`
	CreatedAt int64  `json:"created_at"`
}

type Message struct {
	ID       int64  `json:"id,omitempty"`
	RoomID   string `json:"room_id"`
	SenderID string `json:"sender_id"`
	Content  string `json:"content"`
	SentAt   int64  `json:"sent_at"`
}

type WSMessage struct {
	Type     string `json:"type"`
	RoomID   string `json:"room_id,omitempty"`
	SenderID string `json:"sender_id,omitempty"`
	Content  string `json:"content,omitempty"`
	SentAt   int64  `json:"sent_at,omitempty"`
}
