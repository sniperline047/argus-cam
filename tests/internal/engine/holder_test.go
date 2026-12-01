package engine_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"argus/internal/engine"
)

func quit(t *testing.T, eng *engine.Engine) {
	t.Helper()
	rec := httptest.NewRecorder()
	eng.Proxy().ServeHTTP(rec, httptest.NewRequest("GET", "http://argus.example/api/quit", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("asking the fake engine to quit: got HTTP %d", rec.Code)
	}
}

func TestHolderReplacingAnEngineIsNotADeath(t *testing.T) {
	h := engine.NewHolder()
	if h.Current() != nil {
		t.Fatal("a new holder already holds an engine")
	}
	first := startFake(t, engine.Options{})
	second := startFake(t, engine.Options{})

	if old := h.Use(first); old != nil {
		t.Errorf("first Use returned %p, want nothing to stop", old)
	}
	if old := h.Use(second); old != first {
		t.Errorf("second Use returned %p, want the first engine %p", old, first)
	}
	if h.Current() != second {
		t.Error("Current is not the engine in use")
	}
	first.Stop()
	if closed(h.Died(), 300*time.Millisecond) {
		t.Error("stopping a replaced engine was reported as the engine dying")
	}
	h.Stop()
}

func TestHolderReportsAnEngineThatDiesOnItsOwn(t *testing.T) {
	h := engine.NewHolder()
	eng := startFake(t, engine.Options{})
	h.Use(eng)
	if closed(h.Died(), 100*time.Millisecond) {
		t.Fatal("Died closed while the engine was still running")
	}
	quit(t, eng)
	if !closed(h.Died(), 5*time.Second) {
		t.Fatal("an engine that exited on its own was not reported")
	}
	if h.Current() != eng {
		t.Error("the dead engine is no longer Current; the caller needs it to stop and replace it")
	}
	h.Stop()
}

func TestHolderStop(t *testing.T) {
	h := engine.NewHolder()
	h.Stop()
	eng := startFake(t, engine.Options{})
	h.Use(eng)
	h.Stop()
	if h.Current() != nil {
		t.Error("Current still returns an engine after Stop")
	}
	if !closed(eng.Done(), time.Second) {
		t.Error("Stop did not end the engine")
	}
	if closed(h.Died(), 300*time.Millisecond) {
		t.Error("stopping the holder was reported as the engine dying")
	}
	h.Stop()
}
