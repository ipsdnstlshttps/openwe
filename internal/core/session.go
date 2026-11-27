package core

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"openwe/internal/profile"
	"time"
)

// Only non-secret identity and normalized status are exposed to UI clients.
func ProfileID(p profile.Profile) string {
	p.Routes = nil
	data, _ := json.Marshal(p)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

type ServiceEvent struct {
	Time    time.Time
	Message string
	Level   string `json:"Level,omitempty"`
}
