package door_test

import (
	"strings"
	"testing"
	"time"

	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/tailcfg"

	"argus/internal/door"
)

func TestCallerFrom(t *testing.T) {
	user := &tailcfg.UserProfile{ID: 7, LoginName: "owner@example.com"}
	c, err := door.CallerFrom(&apitype.WhoIsResponse{
		Node:        &tailcfg.Node{StableID: "nABC", Name: "laptop.example.ts.net.", ComputedName: "laptop", User: 7},
		UserProfile: user,
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := (door.Caller{ID: "nABC", Name: "laptop", Login: "owner@example.com"}); c != want {
		t.Errorf("a person's own device: %+v, want %+v", c, want)
	}

	c, err = door.CallerFrom(&apitype.WhoIsResponse{
		Node:        &tailcfg.Node{StableID: "nTAG", Name: "server.example.ts.net.", User: 7, Tags: []string{"tag:server"}},
		UserProfile: user,
	})
	if err != nil || !c.Tagged || c.Name != "server.example.ts.net" {
		t.Errorf("a tagged device: %+v %v", c, err)
	}

	c, err = door.CallerFrom(&apitype.WhoIsResponse{
		Node: &tailcfg.Node{StableID: "nOUT", ComputedName: "visitor", User: 9,
			Hostinfo: (&tailcfg.Hostinfo{ShareeNode: true}).View()},
		UserProfile: &tailcfg.UserProfile{ID: 9, LoginName: "owner@example.com"},
	})
	if err != nil || !c.Outside || c.Tagged {
		t.Errorf("a device of another network: %+v %v", c, err)
	}

	c, err = door.CallerFrom(&apitype.WhoIsResponse{
		Node:        &tailcfg.Node{StableID: "nSHARED", ComputedName: "lent-machine", User: 9, Sharer: 11},
		UserProfile: &tailcfg.UserProfile{ID: 9, LoginName: "owner@example.com"},
	})
	if err != nil || !c.Outside {
		t.Errorf("a device that someone else shared in: %+v %v", c, err)
	}

	for name, who := range map[string]*apitype.WhoIsResponse{
		"no user profile":      {Node: &tailcfg.Node{StableID: "n1", User: 7}},
		"device with no user":  {Node: &tailcfg.Node{StableID: "n1"}, UserProfile: &tailcfg.UserProfile{LoginName: "owner@example.com"}},
		"profile of another":   {Node: &tailcfg.Node{StableID: "n1", User: 8}, UserProfile: user},
		"profile with no name": {Node: &tailcfg.Node{StableID: "n1", User: 7}, UserProfile: &tailcfg.UserProfile{ID: 7}},
	} {
		c, err := door.CallerFrom(who)
		if err != nil || c.Login != "" {
			t.Errorf("%s: login %q, error %v; want no login", name, c.Login, err)
		}
		if why := (&door.Door{Allowed: []string{"owner@example.com"}}).Refusal(c); why == "" {
			t.Errorf("%s: let through", name)
		}
	}

	for name, who := range map[string]*apitype.WhoIsResponse{
		"no answer":         nil,
		"no device":         {UserProfile: user},
		"device with no ID": {Node: &tailcfg.Node{User: 7}, UserProfile: user},
	} {
		if _, err := door.CallerFrom(who); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestSignInLink(t *testing.T) {
	for message, want := range map[string]string{
		"To start this tsnet server, restart with TS_AUTHKEY set, or go to: https://login.example.test/a/abc123": "https://login.example.test/a/abc123",
		"go to https://login.example.test/a/abc123 now\n":                                                        "https://login.example.test/a/abc123",
		"AuthLoop: state is Running; done":                                                                       "",
		"":                                                                                                       "",
	} {
		if got := door.SignInLink(message); got != want {
			t.Errorf("%q: got %q, want %q", message, got, want)
		}
	}
}

func TestUserLogShowsTheSignInLinkInPlainWords(t *testing.T) {
	log := &logs{}
	clk := &clock{now: time.Unix(1_700_000_000, 0)}
	say := door.UserLog(log.logf, clk.Now, false)
	say("tsnet starting with hostname %q, varRoot %q", "spare-door", "/made/up")
	say("LocalBackend state is %v; running StartLoginInteractive...", "NeedsLogin")
	if len(log.lines) != 0 {
		t.Errorf("Tailscale's own chatter reached the log: %s", log.all())
	}
	for range 5 {
		say("To start this tsnet server, restart with TS_AUTHKEY set, or go to: %s", "https://login.example.test/a/abc123")
	}
	if n := log.count("open this link and approve the new device: https://login.example.test/a/abc123"); n != 1 || len(log.lines) != 1 {
		t.Errorf("the sign-in link was logged %d times in %d lines, want once:\n%s", n, len(log.lines), log.all())
	}
	if strings.Contains(log.all(), "TS_AUTHKEY") || strings.Contains(log.all(), "tsnet") {
		t.Errorf("Tailscale's own wording reached the log: %s", log.all())
	}
	say("To start this tsnet server, restart with TS_AUTHKEY set, or go to: %s", "https://login.example.test/a/def456")
	if !log.has("https://login.example.test/a/def456") {
		t.Error("a new sign-in link was not shown at once")
	}
	clk.add(61 * time.Second)
	say("To start this tsnet server, restart with TS_AUTHKEY set, or go to: %s", "https://login.example.test/a/def456")
	if n := log.count("https://login.example.test/a/def456"); n != 2 {
		t.Errorf("after a minute the link was logged %d times in all, want 2", n)
	}
}

func TestUserLogPassesEverythingWhenDebugging(t *testing.T) {
	log := &logs{}
	say := door.UserLog(log.logf, time.Now, true)
	say("AuthLoop: state is %v; done", "Running")
	if !log.has("argus-door: Tailscale: AuthLoop: state is Running; done") {
		t.Errorf("log: %s", log.all())
	}
}
