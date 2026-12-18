package main

import (
    "context"
    "net/http/httptest"
    "strings"
    "testing"
    "time"

    "github.com/Bobsans/DarkWS/go/v5/client"
    "github.com/Bobsans/DarkWS/go/v5/server"
)

func TestChat(t *testing.T) {
    s := server.New(&server.Options{Authenticate: nickname})
    defer s.Close()
    registerChat(s, &History{})
    host := httptest.NewServer(s)
    defer host.Close()
    ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
    defer cancel()
    c, err := client.Dial(ctx, "ws"+strings.TrimPrefix(host.URL, "http"), nil)
    if err != nil {
        t.Fatal(err)
    }
    defer c.Close()
    if err := c.Authenticate(ctx, "Alice"); err != nil {
        t.Fatal(err)
    }
    events, err := c.Subscribe("chat:message")
    if err != nil {
        t.Fatal(err)
    }
    defer events.Close()
    if _, err := c.Call(ctx, "chat:send", SendInput{Text: "hi"}); err != nil {
        t.Fatal(err)
    }
    select {
    case data := <-events.C:
        if !strings.Contains(string(data), `"text":"hi"`) {
            t.Fatalf("unexpected event %s", data)
        }
    case <-ctx.Done():
        t.Fatal(ctx.Err())
    }
}
