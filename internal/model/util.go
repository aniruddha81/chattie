package model

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"math/big"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	idChars = "0123456789ABCDEFGHJKLMNPQRSTUVWXYZ"

	MaxContentLen = 2000
	MaxNameLen    = 40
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
