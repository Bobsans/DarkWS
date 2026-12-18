package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestDisabledDeadlinesKeepSendingIdlePings(t *testing.T) {
	c, ws, _ := open(t, Options{
		MaxMessageBytes: -1, SendTimeout: NoTimeout, ControlTimeout: NoTimeout,
		PongTimeout: NoTimeout, PingInterval: 50 * time.Millisecond,
	})
	if readText(t, ws) != "ping" || readText(t, ws) != "ping" || c.State() != Connected {
		t.Fatal(c.Stats())
	}
}

func TestSharedClientTranscript(t *testing.T) {
	raw, err := os.ReadFile("../../protocol/test-vectors/clients.json")
	if errors.Is(err, os.ErrNotExist) {
		t.Skip("fixtures only ship in the full repository")
	}
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Sessions []struct {
			Reply                 string
			AllowAnonymous, Ready bool
		}
		Action     string
		Disconnect struct {
			Action       string
			Sent, Reopen bool
		}
		BeforeAuth, AfterAuth json.RawMessage
		Expected              int
		Ignored               []string
		OneWay                []map[string]any
		Requests              []struct {
			Action string
			Reply  map[string]any
		}
		Stats Stats
	}
	if err := json.Unmarshal(raw, &f); err != nil || len(f.Sessions) == 0 {
		t.Fatalf("contract: %v", err)
	}
	for _, session := range f.Sessions {
		t.Run(fmt.Sprint(session.Reply, session.AllowAnonymous), func(t *testing.T) {
			url, sockets := peer(t)
			observed := make(chan string, 4)
			sent := make(chan string, 16)
			c, err := New(url, &Options{
				Token:            func(context.Context) (string, error) { return "fixture", nil },
				DisableReconnect: true, DisableHeartbeat: true, AllowAnonymous: session.AllowAnonymous,
				LenientProtocol: true, CloseTimeout: 100 * time.Millisecond,
				OnMessage: func(_ string, data json.RawMessage) { observed <- string(data) },
				OnSend:    func(action, _ string) { sent <- action },
			})
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			sub, err := Subscribe[int](c, f.Action)
			if err != nil {
				t.Fatal(err)
			}
			queued := call(t.Context(), c, "queued")
			ws := await(t, sockets)
			defer ws.CloseNow()
			if got := readText(t, ws); got != "auth:fixture" {
				t.Fatal(got)
			}
			send(t, ws, string(f.BeforeAuth))
			send(t, ws, session.Reply)
			if session.Reply == "auth:success" {
				send(t, ws, fmt.Sprintf(`{"id":%s}`, readCall(t, ws)["id"]))
			}
			result := await(t, queued)
			if session.Reply == "auth:failed" && !errors.Is(result.err, ErrAuthentication) || session.Reply == "auth:success" && result.err != nil {
				t.Fatal(result.err)
			}
			if await(t, sent) != "auth" || c.Stats().Notifications != 0 || (c.State() == Connected) != session.Ready {
				t.Fatal(c.Stats())
			}
			if !session.Ready {
				return
			}
			for _, text := range f.Ignored {
				send(t, ws, text)
			}
			send(t, ws, string(f.AfterAuth))
			if await(t, sub.C) != f.Expected || await(t, observed) != fmt.Sprint(f.Expected) {
				t.Fatal("wrong broadcast")
			}
			ids := map[string]bool{}
			for _, item := range f.OneWay {
				var args []any
				if data, ok := item["data"]; ok {
					args = append(args, data)
				}
				if err := c.SendAction(t.Context(), item["action"].(string), args...); err != nil {
					t.Fatal(err)
				}
				var got map[string]any
				if err := json.Unmarshal([]byte(readText(t, ws)), &got); err != nil {
					t.Fatal(err)
				}
				id, _ := got["id"].(string)
				delete(got, "id")
				if id == "" || ids[id] || !reflect.DeepEqual(got, item) {
					t.Fatal(id, got)
				}
				ids[id] = true
			}
			baseline := c.Stats()
			for _, item := range f.Requests {
				done := make(chan error, 1)
				expected := item.Reply["data"]
				go func() {
					value, err := Request[*int](t.Context(), c, item.Action)
					if err == nil && !reflect.DeepEqual(expected, valueAsJSON(value)) {
						err = errors.New("wrong response")
					}
					done <- err
				}()
				item.Reply["id"] = readCall(t, ws)["id"]
				text, err := json.Marshal(item.Reply)
				if err != nil {
					t.Fatal(err)
				}
				send(t, ws, string(text))
				err = await(t, done)
				code, failed := item.Reply["error"]
				_, present := item.Reply["data"]
				var response *ResponseError
				switch {
				case failed:
					if !errors.As(err, &response) || response.Code != code {
						t.Fatal(err)
					}
				case !present:
					if !errors.Is(err, ErrNoData) {
						t.Fatal(err)
					}
				case err != nil:
					t.Fatal(err)
				}
			}
			stats := c.Stats()
			if stats.Requests-baseline.Requests != f.Stats.Requests || stats.RequestErrors-baseline.RequestErrors != f.Stats.RequestErrors ||
				stats.Notifications != f.Stats.Notifications || stats.PendingRequests != f.Stats.PendingRequests || stats.Subscriptions != f.Stats.Subscriptions {
				t.Fatal(stats)
			}
			drop := call(t.Context(), c, f.Disconnect.Action)
			if action, _ := textField(readCall(t, ws)["action"]); action != f.Disconnect.Action {
				t.Fatal(action)
			}
			ws.CloseNow()
			var loss *ConnectionError
			if err := await(t, drop).err; !errors.As(err, &loss) || loss.Sent != f.Disconnect.Sent {
				t.Fatal(err)
			}
			await(t, c.Done())
			if _, err := c.CallWithOptions(t.Context(), "stopped", RequestOptions{ConnectionClosedRetries: 1}); !errors.Is(err, ErrDisconnected) {
				t.Fatal(err)
			}
			if (c.Stats().ConnectionAttempts > 1) != f.Disconnect.Reopen {
				t.Fatal(c.Stats())
			}
		})
	}
}

func valueAsJSON(n *int) any {
	if n == nil {
		return nil
	}
	return float64(*n)
}

func TestTemporaryFirstUpgradeFailureRecovers(t *testing.T) {
	var count atomic.Int32
	sockets := make(chan *websocket.Conn, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if count.Add(1) == 1 {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		sockets <- ws
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	c, err := Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), &Options{ReconnectDelay: 10 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	defer await(t, sockets).CloseNow()
	if c.Stats().ConnectionAttempts != 2 || c.Stats().Reconnections != 1 {
		t.Fatal(c.Stats())
	}
}
