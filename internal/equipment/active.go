package equipment

import (
	"sync"
	"sync/atomic"
)

// ActiveProfiles holds the committed equipment snapshot shared by ingest and
// reload. Ingest must retain the acquisition until its catalog write returns.
type ActiveProfiles struct {
	gate     sync.RWMutex
	snapshot atomic.Pointer[Profiles]
}

func NewActiveProfiles(initial *Profiles) *ActiveProfiles {
	a := new(ActiveProfiles)
	a.snapshot.Store(initial)
	return a
}

// Snapshot reads the last committed snapshot without blocking re-match.
func (a *ActiveProfiles) Snapshot() *Profiles { return a.snapshot.Load() }

func (a *ActiveProfiles) Acquire() (*Profiles, func()) {
	a.gate.RLock()
	return a.Snapshot(), a.gate.RUnlock
}

// Replace excludes ingest while rematch commits and keeps the previous snapshot
// if rematch fails. Callers serialize building and replacing reload candidates.
func (a *ActiveProfiles) Replace(candidate *Profiles, rematch func() error) error {
	return a.Update(func() (*Profiles, error) { return candidate, rematch() })
}

// Update excludes ingest until the caller commits the candidate. A nil
// candidate is a no-op (for example, replay of an already applied reload).
func (a *ActiveProfiles) Update(commit func() (*Profiles, error)) error {
	a.gate.Lock()
	defer a.gate.Unlock()
	candidate, err := commit()
	if err == nil && candidate != nil {
		a.snapshot.Store(candidate)
	}
	return err
}

func (a *ActiveProfiles) Match(makeName, model, lensName string) (string, string) {
	return a.Snapshot().Match(makeName, model, lensName)
}

func (a *ActiveProfiles) AcceptsRawExtension(cameraID, extension string) bool {
	return a.Snapshot().AcceptsRawExtension(cameraID, extension)
}
