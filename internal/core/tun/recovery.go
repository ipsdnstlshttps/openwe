package tun

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"openwe/internal/profile"
)

// RecoveryDelay bounds the cost of leaving a requested connection offline indefinitely.
type RecoveryDelay struct{ next time.Duration }

func (r *RecoveryDelay) Next(connectedFor, first time.Duration) time.Duration {
	if r.next == 0 || connectedFor >= time.Minute {
		r.next = first
	}
	delay := r.next
	r.next = min(2*delay, time.Minute)
	return delay
}

func WaitRecovery(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return ctx.Err() == nil
	}
}

// AwaitNetworkRelease waits for the OS to confirm that the previous session
// is gone. While it waits, it neither tears down routes nor starts a worker.
func AwaitNetworkRelease(ctx context.Context, verify func() error) bool {
	var delay RecoveryDelay
	for WaitRecovery(ctx, delay.Next(0, time.Second)) {
		if verify() == nil {
			return ctx.Err() == nil
		}
	}
	return false
}

var ErrTransient = errors.New("временная ошибка сети Openwe")

// Intent is written only by the privileged service. Boot and Owner bind the
// last accepted profile to a single login owner and one operating system boot.
type Intent struct {
	Profile        profile.Profile
	Name           string
	ResumeAfterVPN bool
}

type IntentJournal struct{ Path, Boot, Owner string }

type journalEntry struct {
	Boot, Owner string
	Intent      Intent
}

func (j IntentJournal) Load() (Intent, bool) {
	if j.Path == "" || j.Boot == "" {
		return Intent{}, false
	}
	file, err := os.Open(j.Path)
	if err != nil {
		return Intent{}, false
	}
	defer file.Close()
	var entry journalEntry
	decoder := json.NewDecoder(io.LimitReader(file, 256<<10))
	if decoder.Decode(&entry) != nil || decoder.Decode(new(any)) != io.EOF ||
		entry.Boot != j.Boot || entry.Owner != j.Owner || entry.Intent.Profile.Validate() != nil ||
		entry.Intent.Name != profile.SafeName(entry.Intent.Name) {
		return Intent{}, false
	}
	return entry.Intent, true
}

func (j IntentJournal) Save(intent Intent) error {
	if j.Path == "" || j.Boot == "" {
		return nil
	}
	f, err := os.CreateTemp(filepath.Dir(j.Path), ".intent-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(journalEntry{Boot: j.Boot, Owner: j.Owner, Intent: intent})
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), j.Path)
}

func (j IntentJournal) Clear() error {
	if j.Path == "" {
		return nil
	}
	if err := os.Remove(j.Path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
