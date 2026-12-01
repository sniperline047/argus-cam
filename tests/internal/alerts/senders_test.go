package alerts_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"argus/internal/alerts"
	"argus/internal/config"
	"argus/internal/events"
	"argus/internal/settings"
)

var sample = alerts.Alert{
	Title:   "Camera not answering",
	Message: "Patio stopped answering.",
	Event:   events.Event{ID: 7, Kind: events.Offline, Camera: "cam1", Time: time.Date(2026, 11, 30, 4, 0, 0, 0, time.UTC)},
}

func TestNtfy(t *testing.T) {
	var path, title, auth, body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		path, title, auth, body = r.URL.Path, r.Header.Get("Title"), r.Header.Get("Authorization"), string(data)
	}))
	defer srv.Close()

	n := alerts.NtfySender{URL: srv.URL + "/", Topic: "argus-test", Token: "tk_test", Client: srv.Client()}
	if err := n.Send(t.Context(), sample); err != nil {
		t.Fatal(err)
	}
	if path != "/argus-test" || title != sample.Title || auth != "Bearer tk_test" || body != sample.Message {
		t.Errorf("ntfy got path %q title %q auth %q body %q", path, title, auth, body)
	}

	n.Token = ""
	if err := n.Send(t.Context(), sample); err != nil || auth != "" {
		t.Errorf("without a token: %v, Authorization %q", err, auth)
	}
}

func TestWebhook(t *testing.T) {
	var got map[string]any
	var contentType string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		contentType = r.Header.Get("Content-Type")
		_ = json.NewDecoder(r.Body).Decode(&got)
	}))
	defer srv.Close()

	if err := (alerts.WebhookSender{URL: srv.URL, Client: srv.Client()}).Send(t.Context(), sample); err != nil {
		t.Fatal(err)
	}
	if contentType != "application/json" || got["title"] != sample.Title || got["message"] != sample.Message ||
		got["kind"] != "offline" || got["camera"] != "cam1" || got["time"] != "2026-11-30T04:00:00Z" {
		t.Errorf("webhook got %v (%s)", got, contentType)
	}
}

func TestFailuresAreErrorsWithoutTheAddress(t *testing.T) {
	refuse := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "no", http.StatusTooManyRequests)
	}))
	defer refuse.Close()
	if err := (alerts.WebhookSender{URL: refuse.URL, Client: refuse.Client()}).Send(t.Context(), sample); err == nil || !strings.Contains(err.Error(), "429") {
		t.Errorf("a refused webhook: %v", err)
	}

	gone := httptest.NewServer(http.NotFoundHandler())
	secretURL := gone.URL + "/hooks/secret-token-123"
	gone.Close()
	err := (alerts.WebhookSender{URL: secretURL}).Send(t.Context(), sample)
	if err == nil {
		t.Fatal("sending to a closed server succeeded")
	}
	if strings.Contains(err.Error(), "secret-token-123") {
		t.Errorf("the error shows the webhook address, which may hold a secret: %v", err)
	}
}

func TestLogSenderAndSenderList(t *testing.T) {
	var line string
	l := alerts.LogSender{Logf: func(format string, args ...any) {
		line = strings.TrimSpace(strings.ReplaceAll(format, "%s", "") + " " + args[0].(string) + " " + args[1].(string))
	}}
	if err := l.Send(t.Context(), sample); err != nil || !strings.Contains(line, "Patio stopped answering.") {
		t.Errorf("log sender: %v, %q", err, line)
	}

	only := alerts.Senders(config.Alerts{}, func(string, ...any) {})
	if _, ok := only[config.SenderLog]; !ok || len(only) != 1 {
		t.Errorf("with nothing set up: %v, want only the log sender", only)
	}
	all := alerts.Senders(config.Alerts{NtfyURL: "https://ntfy.example", NtfyTopic: "t", WebhookURL: "https://hook.example"}, func(string, ...any) {})
	if len(all) != 3 {
		t.Errorf("with everything set up: %d senders, want 3", len(all))
	}
}

const (
	webhookSecret  = "WEBHOOK-SECRET-7f3a"
	ntfyPathSecret = "NTFY-URL-SECRET-91bc"
	topicSecret    = "TOPIC-SECRET-44de"
	tokenSecret    = "TOKEN-SECRET-c0ffee"
)

func noSecrets(t *testing.T, where, text string) {
	t.Helper()
	for _, secret := range []string{webhookSecret, ntfyPathSecret, topicSecret, tokenSecret} {
		if strings.Contains(text, secret) {
			t.Errorf("%s shows a secret (%s): %s", where, secret, text)
		}
	}
}

func TestNtfyRequestShape(t *testing.T) {
	var method, path, title, auth, body, query string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		method, path, title, auth, body, query = r.Method, r.URL.Path, r.Header.Get("Title"), r.Header.Get("Authorization"), string(data), r.URL.RawQuery
	}))
	defer srv.Close()
	for _, base := range []string{srv.URL, srv.URL + "/", srv.URL + "//", srv.URL + "/ntfy", srv.URL + "/ntfy/"} {
		n := alerts.NtfySender{URL: base, Topic: "argus", Token: tokenSecret, Client: srv.Client()}
		if err := n.Send(t.Context(), sample); err != nil {
			t.Fatalf("base %s: %v", base, err)
		}
		want := "/argus"
		if strings.Contains(base, "/ntfy") {
			want = "/ntfy/argus"
		}
		if method != http.MethodPost || path != want || query != "" {
			t.Errorf("base %s: %s %s?%s, want POST %s", base, method, path, query, want)
		}
		if title != sample.Title || body != sample.Message || auth != "Bearer "+tokenSecret {
			t.Errorf("base %s: title %q body %q auth %q", base, title, body, auth)
		}
	}
}

func TestWebhookRequestShape(t *testing.T) {
	var method string
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method = r.Method
		got = nil
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	router := alerts.Alert{Title: "Router not answering", Message: "Hall router is not answering.",
		Event: events.Event{ID: 9, Kind: events.RouterDown, Router: "router1", Time: time.Date(2026, 11, 30, 5, 0, 0, 0, time.UTC)}}
	if err := (alerts.WebhookSender{URL: srv.URL + "/hooks/x?k=v", Client: srv.Client()}).Send(t.Context(), router); err != nil {
		t.Fatalf("a 204 answer was treated as a failure: %v", err)
	}
	if method != http.MethodPost {
		t.Errorf("method = %s, want POST", method)
	}
	want := map[string]any{"title": router.Title, "message": router.Message, "kind": "router_down", "router": "router1", "time": "2026-11-30T05:00:00Z"}
	if len(got) != len(want) {
		t.Errorf("webhook body has fields %v, want exactly %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("webhook %s = %v, want %v", k, got[k], v)
		}
	}
	if _, ok := got["camera"]; ok {
		t.Error("an empty camera was sent")
	}
	if _, ok := got["id"]; ok {
		t.Error("the internal event id was sent")
	}
}

func TestSendersNeedEveryDetail(t *testing.T) {
	logf := func(string, ...any) {}
	for name, a := range map[string]config.Alerts{
		"ntfy without topic": {NtfyURL: "https://ntfy.example"},
		"ntfy without url":   {NtfyTopic: "t", NtfyToken: "x"},
		"token only":         {NtfyToken: "x"},
	} {
		got := alerts.Senders(a, logf)
		if _, ok := got[config.SenderNtfy]; ok {
			t.Errorf("%s: an ntfy sender was built", name)
		}
		if _, ok := got[config.SenderLog]; !ok {
			t.Errorf("%s: the log sender is missing", name)
		}
	}
	if got := alerts.Senders(config.Alerts{WebhookURL: "https://hook.example"}, logf); len(got) != 2 || got[config.SenderWebhook] == nil {
		t.Errorf("webhook only: %v", got)
	}
}

func TestSecretsNeverAppearInErrorsOrLogs(t *testing.T) {
	gone := httptest.NewServer(http.NotFoundHandler())
	goneURL := gone.URL
	gone.Close()
	fail := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "you sent "+r.URL.String()+" "+r.Header.Get("Authorization"), http.StatusInternalServerError)
	}))
	defer fail.Close()
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}))
	defer slow.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, r.URL.String()+"/again", http.StatusFound)
	}))
	defer redirect.Close()
	quick := &http.Client{Timeout: 100 * time.Millisecond}

	senders := map[string]alerts.Notifier{}
	for name, base := range map[string]string{"closed": goneURL, "error": fail.URL, "slow": slow.URL, "redirect": redirect.URL} {
		senders["webhook "+name] = alerts.WebhookSender{URL: base + "/hooks/" + webhookSecret, Client: quick}
		senders["ntfy "+name] = alerts.NtfySender{URL: base + "/" + ntfyPathSecret, Topic: topicSecret, Token: tokenSecret, Client: quick}
	}
	senders["webhook unknown scheme"] = alerts.WebhookSender{URL: "gopher://127.0.0.1:1/" + webhookSecret, Client: quick}

	for name, n := range senders {
		err := n.Send(t.Context(), sample)
		if err == nil {
			t.Errorf("%s: sending succeeded", name)
			continue
		}
		noSecrets(t, name+" error", err.Error())

		log := &captured{}
		s := base()
		s.AlertSender = "under test"
		d := alerts.NewDispatcher(func() settings.Settings { return s }, map[string]alerts.Notifier{"under test": n}, log.logf)
		d.Attempts, d.Backoff, d.SendTimeout = 2, time.Millisecond, 200*time.Millisecond
		d.Now = func() time.Time { return time.Date(2026, 11, 30, 12, 0, 0, 0, time.Local) }
		ctx, cancel := context.WithCancel(t.Context())
		go d.Run(ctx)
		d.Notify(events.Event{Kind: events.Offline, Camera: "cam1"}, "Camera not answering", "Patio stopped answering.")
		waitFor(t, name+" to give up", func() bool { return strings.Contains(log.all(), "could not send") })
		cancel()
		noSecrets(t, name+" log", log.all())
	}
}

func TestBadAddressDetailsStayOutOfErrors(t *testing.T) {
	for name, n := range map[string]alerts.Notifier{
		"ntfy topic with a bad escape": alerts.NtfySender{URL: "http://127.0.0.1:1/" + ntfyPathSecret, Topic: topicSecret + "%zz", Token: tokenSecret},
		"ntfy topic with a space":      alerts.NtfySender{URL: "http://127.0.0.1:1", Topic: topicSecret + " x%", Token: tokenSecret},
		"webhook with a bad escape":    alerts.WebhookSender{URL: "http://127.0.0.1:1/" + webhookSecret + "%zz"},
		"webhook with a control byte":  alerts.WebhookSender{URL: "http://127.0.0.1:1/" + webhookSecret + "\x7f"},
	} {
		err := n.Send(t.Context(), sample)
		if err == nil {
			t.Errorf("%s: sending succeeded", name)
			continue
		}
		noSecrets(t, name+" error", err.Error())
	}
}
