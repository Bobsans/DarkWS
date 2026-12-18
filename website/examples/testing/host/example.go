package example_test

import (
    "context"
    "testing"

    "github.com/Bobsans/DarkWS/go/v5/server"
    dwtest "github.com/Bobsans/DarkWS/go/v5/testing"
)

func TestDouble(t *testing.T) {
    host := dwtest.NewHost(nil)
    defer host.Close()
    server.Handle(host.Server, "math:double", func(ctx context.Context, n int) (int, error) {
        err := host.Server.Publish(ctx, server.Self(ctx), "calculated", n)
        return 2 * n, err
    })

    conn, err := host.CreateConnection(&server.Session{ID: "alice"})
    if err != nil {
        t.Fatal(err)
    }
    value, err := dwtest.Request[int](t.Context(), conn, "math:double", 21)
    if err != nil || value != 42 {
        t.Fatalf("got %d, error %v", value, err)
    }
    if len(host.Broadcasts()) != 1 || len(conn.SentMessages()) != 2 {
        t.Fatal("expected a notification and a reply")
    }
}
