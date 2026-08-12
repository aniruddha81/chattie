package api

import (
	"encoding/json"
	"log"
	"net/http"
	"strconv"
	"time"

	"chattie/internal/hub"
	"chattie/internal/model"
	"chattie/internal/store"
)

type REST struct {
	store *store.Store
	hub   *hub.Hub
}

func NewREST(store *store.Store, h *hub.Hub) *REST {
	return &REST{store: store, hub: h}
}

func (r *REST) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/health", r.handleHealth)
	mux.HandleFunc("POST /api/register", r.handleRegister)
	mux.HandleFunc("GET /api/messages", r.handleMessages)
	mux.HandleFunc("GET /api/rooms/{id}/members", r.handleRoomMembers)
	mux.HandleFunc("GET /api/rooms", r.handleListRooms)
	mux.HandleFunc("DELETE /api/rooms/{id}", r.handleDeleteRoom)
	mux.HandleFunc("PUT /api/profile", r.handleUpdateProfile)
}

func (r *REST) handleHealth(w http.ResponseWriter, _ *http.Request) {
	if err := r.store.Ping(); err != nil {
		writeError(w, http.StatusServiceUnavailable, "db unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (r *REST) handleRegister(w http.ResponseWriter, req *http.Request) {
	var body struct {
		UserID      string `json:"user_id"`
		DisplayName string `json:"display_name"`
	}
	if req.Body != nil {
		json.NewDecoder(req.Body).Decode(&body)
	}

	now := time.Now().Unix()

	name, hasName := store.SanitizeName(body.DisplayName)

	if body.UserID != "" {
		user, err := r.store.GetUser(body.UserID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "db error")
			return
		}
		if user != nil {
			if hasName && name != user.DisplayName {
				if err := r.store.UpdateDisplayName(user.ID, name); err != nil {
					log.Printf("update display name: %v", err)
				} else {
					user.DisplayName = name
				}
			}
			r.ensureLobbyMember(user.ID, now)
			writeJSON(w, http.StatusOK, user)
			return
		}
	}

	id := store.GenerateUserID()
	for {
		existing, _ := r.store.GetUser(id)
		if existing == nil {
			break
		}
		id = store.GenerateUserID()
	}

	displayName := name
	if !hasName {
		displayName = "Guest-" + id
	}

	user, err := r.store.CreateUser(id, displayName, now)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "create user failed")
		return
	}

	r.ensureLobbyMember(user.ID, now)
	writeJSON(w, http.StatusCreated, user)
}

func (r *REST) ensureLobbyMember(userID string, joinedAt int64) {
	if err := r.store.AddMember("lobby", userID, joinedAt); err != nil {
		log.Printf("ensure lobby member %s: %v", userID, err)
	}
}

func (r *REST) handleMessages(w http.ResponseWriter, req *http.Request) {
	roomID := req.URL.Query().Get("room_id")
	if roomID == "" {
		writeError(w, http.StatusBadRequest, "room_id required")
		return
	}

	userID := req.URL.Query().Get("user_id")
	if userID != "" {
		member, err := r.store.IsMember(roomID, userID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "db error")
			return
		}
		if !member {
			writeError(w, http.StatusForbidden, "not a member of this room")
			return
		}
	}

	limit := 50
	if l := req.URL.Query().Get("limit"); l != "" {
		if n, err := strconv.Atoi(l); err == nil && n > 0 {
			if n > 200 {
				n = 200
			}
			limit = n
		}
	}

	msgs, err := r.store.GetMessages(roomID, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "fetch messages failed")
		return
	}
	if msgs == nil {
		msgs = []model.Message{}
	}
	writeJSON(w, http.StatusOK, msgs)
}

func (r *REST) handleRoomMembers(w http.ResponseWriter, req *http.Request) {
	roomID := req.PathValue("id")
	members, err := r.store.GetRoomMembers(roomID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "fetch members failed")
		return
	}
	if members == nil {
		members = []string{}
	}
	writeJSON(w, http.StatusOK, members)
}

func (r *REST) handleListRooms(w http.ResponseWriter, req *http.Request) {
	userID := req.URL.Query().Get("user_id")
	if userID == "" {
		writeError(w, http.StatusBadRequest, "user_id required")
		return
	}
	rooms, err := r.store.GetUserRooms(userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "fetch rooms failed")
		return
	}
	if rooms == nil {
		rooms = []model.Room{}
	}
	writeJSON(w, http.StatusOK, rooms)
}

func (r *REST) handleDeleteRoom(w http.ResponseWriter, req *http.Request) {
	roomID := req.PathValue("id")
	userID := req.URL.Query().Get("user_id")
	if userID == "" {
		writeError(w, http.StatusBadRequest, "user_id required")
		return
	}

	room, err := r.store.GetRoom(roomID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db error")
		return
	}
	if room == nil {
		writeError(w, http.StatusNotFound, "room not found")
		return
	}
	if room.Type != "group" {
		writeError(w, http.StatusForbidden, "only group rooms can be deleted")
		return
	}
	if room.CreatedBy != userID {
		writeError(w, http.StatusForbidden, "only the creator can delete this room")
		return
	}

	if err := r.store.DeleteRoom(roomID); err != nil {
		writeError(w, http.StatusInternalServerError, "delete failed")
		return
	}

	r.hub.RemoveRoom(roomID)
	r.hub.Broadcast(&model.WSMessage{
		Type:    "system",
		RoomID:  roomID,
		Content: "room_deleted",
	})

	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (r *REST) handleUpdateProfile(w http.ResponseWriter, req *http.Request) {
	var body struct {
		UserID      string `json:"user_id"`
		DisplayName string `json:"display_name"`
	}
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid body")
		return
	}
	name, ok := store.SanitizeName(body.DisplayName)
	if body.UserID == "" || !ok {
		writeError(w, http.StatusBadRequest, "user_id and display_name required")
		return
	}
	user, err := r.store.GetUser(body.UserID)
	if err != nil || user == nil {
		writeError(w, http.StatusNotFound, "user not found")
		return
	}
	if err := r.store.UpdateDisplayName(body.UserID, name); err != nil {
		writeError(w, http.StatusInternalServerError, "update failed")
		return
	}
	user.DisplayName = name
	writeJSON(w, http.StatusOK, user)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
