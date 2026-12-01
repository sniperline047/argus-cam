package alerts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"argus/internal/config"
)

// LogSender writes each alert as a plain line in the app log. It is the default and sends nothing anywhere.
type LogSender struct {
	Logf func(format string, args ...any)
}

// Send writes a to the log.
func (l LogSender) Send(_ context.Context, a Alert) error {
	l.Logf("argus: alert: %s: %s", a.Title, a.Message)
	return nil
}

// NtfySender posts alerts to an ntfy server topic.
type NtfySender struct {
	URL    string
	Topic  string
	Token  string
	Client *http.Client
}

// Send posts a as the message body with its title in the Title header.
func (n NtfySender) Send(ctx context.Context, a Alert) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(n.URL, "/")+"/"+n.Topic, strings.NewReader(a.Message))
	if err != nil {
		return errors.New("sending to ntfy: the ntfy address or topic is not a valid web address")
	}
	req.Header.Set("Title", a.Title)
	if n.Token != "" {
		req.Header.Set("Authorization", "Bearer "+n.Token)
	}
	return do(client(n.Client), req, "ntfy")
}

// WebhookSender posts alerts as JSON to a web address.
type WebhookSender struct {
	URL    string
	Client *http.Client
}

// webhookBody is what a webhook receives.
type webhookBody struct {
	Title   string    `json:"title"`
	Message string    `json:"message"`
	Kind    string    `json:"kind"`
	Camera  string    `json:"camera,omitempty"`
	Router  string    `json:"router,omitempty"`
	Time    time.Time `json:"time"`
}

// Send posts a as JSON with title, message, kind, camera, router and time.
func (w WebhookSender) Send(ctx context.Context, a Alert) error {
	body, err := json.Marshal(webhookBody{
		Title: a.Title, Message: a.Message, Kind: string(a.Event.Kind),
		Camera: a.Event.Camera, Router: a.Event.Router, Time: a.Event.Time,
	})
	if err != nil {
		return fmt.Errorf("sending to the webhook: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.URL, bytes.NewReader(body))
	if err != nil {
		return errors.New("sending to the webhook: the webhook address is not a valid web address")
	}
	req.Header.Set("Content-Type", "application/json")
	return do(client(w.Client), req, "the webhook")
}

// Senders builds a notifier for every sender a has the details for. Nothing is contacted until an alert is sent.
func Senders(a config.Alerts, logf func(format string, args ...any)) map[string]Notifier {
	out := map[string]Notifier{config.SenderLog: LogSender{Logf: logf}}
	if a.NtfyURL != "" && a.NtfyTopic != "" {
		out[config.SenderNtfy] = NtfySender{URL: a.NtfyURL, Topic: a.NtfyTopic, Token: a.NtfyToken}
	}
	if a.WebhookURL != "" {
		out[config.SenderWebhook] = WebhookSender{URL: a.WebhookURL}
	}
	return out
}

func client(c *http.Client) *http.Client {
	if c != nil {
		return c
	}
	return &http.Client{Timeout: 15 * time.Second}
}

func do(c *http.Client, req *http.Request, where string) error {
	resp, err := c.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("sending to %s: %w", where, err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64*1024))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("sending to %s: HTTP %d", where, resp.StatusCode)
	}
	return nil
}
