package engine

import "sync"

// Holder keeps the running video engine and reports when it stops without being replaced.
type Holder struct {
	mu   sync.Mutex
	eng  *Engine
	once sync.Once
	died chan struct{}
}

// NewHolder returns an empty Holder.
func NewHolder() *Holder { return &Holder{died: make(chan struct{})} }

// Use makes eng the current engine and returns the one it replaces, which the caller must stop.
func (h *Holder) Use(eng *Engine) (old *Engine) {
	h.mu.Lock()
	old, h.eng = h.eng, eng
	h.mu.Unlock()
	go func() {
		<-eng.Done()
		h.mu.Lock()
		current := h.eng == eng
		h.mu.Unlock()
		if current {
			h.once.Do(func() { close(h.died) })
		}
	}()
	return old
}

// Current returns the engine in use, or nil after Stop.
func (h *Holder) Current() *Engine {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.eng
}

// Died is closed when the current engine exits on its own.
func (h *Holder) Died() <-chan struct{} { return h.died }

// Stop ends the current engine and leaves the Holder empty.
func (h *Holder) Stop() {
	h.mu.Lock()
	eng := h.eng
	h.eng = nil
	h.mu.Unlock()
	if eng != nil {
		eng.Stop()
	}
}
