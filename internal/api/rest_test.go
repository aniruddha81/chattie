package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"chattie/internal/hub"
	"chattie/internal/model"
	"chattie/internal/repo/memory"
)

// newTestREST wires the REST handlers against the in-memory repo so the
// tests never touch SQLite or the filesystem.
func newTestREST(t *testing.T) (*REST, *memory.Store) {
	t.Helper()
	st := memory.New()
	if err := st.EnsureLobby(); err != nil {
		t.Fatalf("ensure lobby: %v", err)
	}
	return NewREST(st, hub.New()), st
}

func TestHealthReportsDBFailure(t *testing.T) {
	rest, st := newTestREST(t)
	st.PingErr = errors.New("boom")

	rec := httptest.NewRecorder()
	rest.handleHealth(rec, httptest.NewRequest(http.MethodGet, "/api/health", nil))

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("want 503, got %d", rec.Code)
	}
}

func TestRegisterCreatesUserAndJoinsLobby(t *testing.T) {
	rest, st := newTestREST(t)

	req := httptest.NewRequest(http.MethodPost, "/api/register",
		strings.NewReader(`{"display_name":"Ada"}`))
	rec := httptest.NewRecorder()
	rest.handleRegister(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("want 201, got %d (%s)", rec.Code, rec.Body)
	}

	var u model.User
	if err := json.Unmarshal(rec.Body.Bytes(), &u); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if u.ID == "" || u.DisplayName != "Ada" {
		t.Fatalf("unexpected user: %+v", u)
	}

	member, _ := st.IsMember("lobby", u.ID)
	if !member {
		t.Fatalf("new user was not added to the lobby")
	}
}
